package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Set by the image build.
var version, sourceURL = "dev", "https://github.com/dodgerbluee/underthetree"

type app struct {
	db   *sql.DB
	auth authConfig
	key  []byte
	logs *logBuffer
}

var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,39}$`)

func main() {
	if err := run(); err != nil {
		slog.Error("Stopped", "error", err)
		os.Exit(1)
	}
}

func env(key, fallback string) string {
	if value, ok := os.LookupEnv(key); ok {
		return value
	}
	return fallback
}

func listenAddress() (string, error) {
	address := env("ADDR", "127.0.0.1:8080")
	_, port, err := net.SplitHostPort(address)
	if err == nil {
		_, err = net.LookupPort("tcp", port)
	}
	if err != nil {
		return "", fmt.Errorf("ADDR must be a host and port such as 0.0.0.0:8080: %w", err)
	}
	return address, nil
}

func run() error {
	logs := &logBuffer{}
	slog.SetDefault(slog.New(&logHandler{Handler: slog.NewTextHandler(os.Stdout, nil), buffer: logs}))
	db, err := openDatabase(databasePath())
	if err != nil {
		return err
	}
	defer db.Close()
	a := &app{db: db, logs: logs}
	args := os.Args[1:]
	if len(args) > 0 {
		switch args[0] {
		case "user":
			if len(args) != 2 || !usernamePattern.MatchString(args[1]) {
				return errors.New("usage: christmas user USERNAME, with the password on standard input")
			}
			data, err := io.ReadAll(io.LimitReader(os.Stdin, 1024))
			if err != nil {
				return err
			}
			password := strings.TrimRight(string(data), "\r\n")
			if !passwordLengthAllowed(password) {
				return errors.New("password must be at least 10 characters and at most 256 bytes")
			}
			hash, err := passwordHash(password)
			if err != nil {
				return err
			}
			tx, err := db.Begin()
			if err != nil {
				return err
			}
			defer tx.Rollback()
			if _, err := tx.Exec(`INSERT INTO users (username,password,created) VALUES (?,?,unixepoch())
    ON CONFLICT(username) DO UPDATE SET password=excluded.password,disabled=0`, args[1], hash); err != nil {
				return err
			}
			if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id=(SELECT id FROM users WHERE username=?)`, args[1]); err != nil {
				return err
			}
			return tx.Commit()
		case "import":
			return a.importCommand(args[1:])
		default:
			return errors.New("unknown command")
		}
	}
	if a.key, err = loadKey(filepath.Join(filepath.Dir(databasePath()), "secret.key"), a.secretsSealed); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := a.configureAuth(ctx); err != nil {
		return err
	}
	if err := a.scrub(context.Background()); err != nil {
		slog.Warn("Old secrets may still be readable in the database file", "error", err)
	}
	address, err := listenAddress()
	if err != nil {
		return err
	}
	root := env("WEB_DIR", "web/dist/gift-tracker/browser")
	if _, err := os.Stat(filepath.Join(root, "index.html")); err != nil {
		return fmt.Errorf("Angular build is missing at %s: %w", root, err)
	}
	server := &http.Server{
		Addr:              address,
		Handler:           a.handler(root),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 60 * time.Second,
	}
	stop, release := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer release()
	failed := make(chan error, 1)
	go func() { failed <- server.ListenAndServe() }()
	slog.Info("Listening", "address", server.Addr, "version", version)
	select {
	case err := <-failed:
		return err
	case <-stop.Done():
	}
	finish, cancelFinish := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancelFinish()
	return server.Shutdown(finish)
}

func (a *app) handler(root string) http.Handler {
	mux := http.NewServeMux()
	a.registerAuth(mux)
	a.registerAdmin(mux)
	a.registerAPI(mux)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { problem(w, 404, "Endpoint not found") })
	mux.HandleFunc("GET /healthz", a.health)
	mux.Handle("/", webFiles(root))
	return logRequests(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("X-Frame-Options", "DENY")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
			changes := r.Method != "GET" && r.Method != "HEAD"
			if changes && r.Header.Get("Origin") != a.auth.origin {
				problem(w, 403, "Request origin does not match this app")
				return
			}
			if changes && !csrfAllowed(r) {
				// A page opened before an update has no token and shows this as it is.
				reply(w, 403, map[string]string{"code": "csrf", "error": "This page is out of date. Copy anything you typed, then reload it."})
				return
			}
		}
		mux.ServeHTTP(w, r)
	}))
}

func reply(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if data != nil {
		_ = json.NewEncoder(w).Encode(data)
	}
}

func problem(w http.ResponseWriter, status int, message string) {
	reply(w, status, map[string]string{"error": message})
}

func serverError(w http.ResponseWriter, err error) {
	if errors.Is(err, errPasswordsBusy) {
		problem(w, 429, "Too many people are signing in right now. Try again in a minute.")
		return
	}
	slog.Error("Request failed", "error", err)
	problem(w, 500, "Something went wrong")
}

func decode(w http.ResponseWriter, r *http.Request, out any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		problem(w, 400, "Invalid request")
		return false
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		problem(w, 400, "Invalid request")
		return false
	}
	return true
}

func pathID(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id <= 0 {
		problem(w, 404, "Not found")
		return 0, false
	}
	return id, true
}
