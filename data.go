package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"
)

type exportedTask struct {
	Name      string `json:"name"`
	Yearly    bool   `json:"yearly"`
	FirstYear int    `json:"firstYear"`
	LastYear  *int   `json:"lastYear"`
	DoneIn    []int  `json:"doneIn"`
}

type exportedList struct {
	id         int64
	Group      string      `json:"group"`
	Year       int         `json:"year"`
	SharedWith []share     `json:"sharedWith"`
	Gifts      []gift      `json:"gifts"`
	History    []giftEvent `json:"history"`
}

type exportedData struct {
	App      string    `json:"app"`
	Version  string    `json:"version"`
	Exported time.Time `json:"exported"`
	Profile  struct {
		Username    string `json:"username"`
		DisplayName string `json:"displayName"`
		Email       string `json:"email"`
		Created     *int64 `json:"created"`
		TaxRatePPM  *int64 `json:"taxRatePpm"`
		Picture     []byte `json:"pictureJpeg"`
	} `json:"profile"`
	Groups     []string       `json:"groups"`
	Recipients []string       `json:"recipients"`
	Lists      []exportedList `json:"lists"`
	Checklist  []exportedTask `json:"checklist"`
}

// exportAccount sends everything a person owns as one file. Lists that others share with them
// are left out, even as a name: what someone else plans to give is for that person to pass on.
func (a *app) exportAccount(w http.ResponseWriter, r *http.Request, user account) {
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		serverError(w, err)
		return
	}
	defer tx.Rollback()
	data, err := collectAccount(tx, user)
	if err != nil {
		serverError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="under-the-tree-`+data.Exported.Format(time.DateOnly)+`.json"`)
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	_ = encoder.Encode(data)
}

func collectAccount(tx *sql.Tx, user account) (exportedData, error) {
	data := exportedData{App: "Under the Tree", Version: version, Exported: time.Now().UTC().Truncate(time.Second)}
	data.Profile.Username, data.Profile.DisplayName, data.Profile.Email, data.Profile.Created = user.Username, user.DisplayName, user.Email, user.Created
	err := tx.QueryRow(`SELECT (SELECT rate_ppm FROM account_sales_tax WHERE user_id=?), (SELECT avatar FROM account_preferences WHERE user_id=?)`,
		user.ID, user.ID).Scan(&data.Profile.TaxRatePPM, &data.Profile.Picture)
	if err != nil {
		return data, err
	}
	name := func(row *sql.Rows, name *string) error { return row.Scan(name) }
	rows, err := tx.Query(`SELECT name FROM groups WHERE owner=? ORDER BY name`, user.ID)
	if data.Groups, err = collect(rows, err, name); err != nil {
		return data, err
	}
	rows, err = tx.Query(`SELECT name FROM recipients WHERE owner=? ORDER BY name`, user.ID)
	if data.Recipients, err = collect(rows, err, name); err != nil {
		return data, err
	}
	rows, err = tx.Query(`SELECT l.id,g.name,l.year FROM lists l JOIN groups g ON g.id=l.group_id WHERE l.owner=? ORDER BY l.year DESC,g.name`, user.ID)
	data.Lists, err = collect(rows, err, func(row *sql.Rows, list *exportedList) error { return row.Scan(&list.id, &list.Group, &list.Year) })
	if err != nil {
		return data, err
	}
	for i := range data.Lists {
		list := &data.Lists[i]
		if list.Gifts, err = listGifts(tx, list.id); err != nil {
			return data, err
		}
		if list.SharedWith, err = listShares(tx, list.id); err != nil {
			return data, err
		}
		if list.History, err = listHistory(tx, list.id, 0, -1); err != nil {
			return data, err
		}
	}
	rows, err = tx.Query(`SELECT name,yearly,start_year,last_year,
		(SELECT json_group_array(year) FROM (SELECT year FROM checklist_completions WHERE task_id=t.id ORDER BY year))
		FROM checklist_tasks t WHERE owner=? ORDER BY id`, user.ID)
	data.Checklist, err = collect(rows, err, func(row *sql.Rows, task *exportedTask) error {
		var done []byte
		if err := row.Scan(&task.Name, &task.Yearly, &task.FirstYear, &task.LastYear, &done); err != nil {
			return err
		}
		return json.Unmarshal(done, &task.DoneIn)
	})
	return data, err
}

// deletionRefusal says why someone cannot delete their own account, or is empty when they can.
func deletionRefusal(tx *sql.Tx, user account) (string, error) {
	if !user.HasPassword {
		return "Your account has no password to confirm this with. Ask an administrator to set one.", nil
	}
	var ownsLists, otherAdmin bool
	err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM groups WHERE owner=?) OR EXISTS(SELECT 1 FROM recipients WHERE owner=?),
		EXISTS(SELECT 1 FROM users WHERE instance_admin AND NOT disabled AND id<>?)`, user.ID, user.ID, user.ID).Scan(&ownsLists, &otherAdmin)
	switch {
	case err != nil:
		return "", err
	case ownsLists:
		return "You have gift lists, which would be lost. An administrator can disable your account instead, which keeps them.", nil
	case user.Admin && !otherAdmin:
		return "You are the only administrator. Make someone else one first, in Admin > Users.", nil
	}
	return "", nil
}

func (a *app) accountDeletion(w http.ResponseWriter, r *http.Request, user account) {
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		serverError(w, err)
		return
	}
	defer tx.Rollback()
	refusal, err := deletionRefusal(tx, user)
	result(w, map[string]string{"refusal": refusal}, err)
}

func (a *app) deleteAccount(w http.ResponseWriter, r *http.Request, user account) {
	var input struct{ Password string }
	if !decode(w, r, &input) {
		return
	}
	password, ok := a.confirmAccountPassword(w, r, user, input.Password)
	if !ok {
		return
	}
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		serverError(w, err)
		return
	}
	defer tx.Rollback()
	// Read again, because the account may have changed while the password was checked.
	err = tx.QueryRow(`SELECT `+accountColumns+` FROM users WHERE id=? AND password=?`, user.ID, password).Scan(user.fields()...)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 409, "Your account changed. Sign in again.")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	refusal, err := deletionRefusal(tx, user)
	if err != nil {
		serverError(w, err)
		return
	}
	if refusal != "" {
		problem(w, 409, refusal)
		return
	}
	if _, err := tx.Exec(`DELETE FROM users WHERE id=?`, user.ID); err != nil {
		serverError(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		serverError(w, err)
		return
	}
	slog.Info("Account deleted by its owner", "username", user.Username, "address", clientAddress(r))
	a.cookie(w, sessionCookie, "", -1)
	w.WriteHeader(204)
}
