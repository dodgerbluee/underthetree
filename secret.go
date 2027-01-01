package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const sealedPrefix = "enc:v1:"

// loadKey reads the key that encrypts stored secrets, creating it on first use.
// It lives beside the database in its own file, so a copy of the database alone
// does not reveal them. An empty file, left by a full disk, is replaced only when
// inUse says that nothing was encrypted with the lost key.
func loadKey(path string, inUse func() (bool, error)) ([]byte, error) {
	key, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err == nil && len(key) == 0 {
		used, err := inUse()
		if err != nil {
			return nil, err
		}
		if !used {
			return createKey(path)
		}
	}
	if err != nil {
		return createKey(path)
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("%s is damaged: restore it from a backup, or delete it and enter saved secrets again", path)
	}
	return key, nil
}

// createKey puts the finished file in place in one step, so it is never half written.
func createKey(path string) ([]byte, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".secret-*") // Readable only by its owner.
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", path, err)
	}
	defer os.Remove(file.Name())
	_, err = file.Write(key)
	if err := errors.Join(err, file.Sync(), file.Close()); err != nil {
		return nil, fmt.Errorf("write %s: %w", path, err)
	}
	return key, os.Rename(file.Name(), path)
}

func (a *app) secretsSealed() (sealed bool, err error) {
	err = a.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM login_settings WHERE client_secret LIKE ?)`, sealedPrefix+"%").Scan(&sealed)
	return sealed, err
}

// scrub rewrites the database once, because replacing a readable secret with an
// encrypted one leaves the old bytes in unused parts of the file and its log.
func (a *app) scrub(ctx context.Context) error {
	var done int
	if err := a.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&done); err != nil || done > 0 {
		return err
	}
	if _, err := a.db.ExecContext(ctx, `VACUUM`); err != nil {
		return fmt.Errorf("clear old secrets from the database: %w", err)
	}
	// A checkpoint that another connection blocks is reported in its answer, not as an error.
	var busy, pages, moved int
	if err := a.db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &pages, &moved); err != nil {
		return fmt.Errorf("clear old secrets from the database log: %w", err)
	}
	if busy != 0 {
		return errors.New("clear old secrets from the database log: the database is in use")
	}
	// Last, so that anything that failed above is tried again at the next start.
	if _, err := a.db.ExecContext(ctx, `PRAGMA user_version=1`); err != nil {
		return fmt.Errorf("record that old secrets were cleared: %w", err)
	}
	return nil
}

func (a *app) cipher() (cipher.AEAD, error) {
	block, err := aes.NewCipher(a.key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (a *app) seal(secret string) (string, error) {
	if secret == "" {
		return "", nil
	}
	box, err := a.cipher()
	if err != nil {
		return "", err
	}
	nonce := make([]byte, box.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return sealedPrefix + base64.RawStdEncoding.EncodeToString(box.Seal(nonce, nonce, []byte(secret), nil)), nil
}

// unseal also accepts secrets saved before encryption was added.
func (a *app) unseal(stored string) (string, error) {
	encoded, sealed := strings.CutPrefix(stored, sealedPrefix)
	if !sealed {
		return stored, nil
	}
	data, err := base64.RawStdEncoding.DecodeString(encoded)
	if err != nil {
		return "", err
	}
	box, err := a.cipher()
	if err != nil {
		return "", err
	}
	if len(data) < box.NonceSize() {
		return "", errors.New("stored secret is too short")
	}
	plain, err := box.Open(nil, data[:box.NonceSize()], data[box.NonceSize():], nil)
	return string(plain), err
}
