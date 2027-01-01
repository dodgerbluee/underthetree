package main

import (
	"database/sql"
	"net/http"
	"strconv"
)

type giftEvent struct {
	ID        int64  `json:"id"`
	Actor     string `json:"actor"`
	Action    string `json:"action"`
	Recipient string `json:"recipient"`
	Items     string `json:"items"`
	Created   int64  `json:"created"`
}

// Snapshot names in the same transaction as the change. Later edits or deletions
// must not rewrite the history of a shared list.
func recordGift(tx *sql.Tx, list, id int64, user account, action string, wholeBundle bool) error {
	_, err := tx.Exec(`INSERT INTO gift_history(list_id,actor,action,recipient,items)
 SELECT ?,?,?,recipient,group_concat(name,' + ') FROM (
   SELECT r.name AS recipient,g.name AS name FROM gifts g
   JOIN recipients r ON r.id=g.recipient_id
   LEFT JOIN gift_order o ON o.gift_id=g.id
   WHERE g.list_id=? AND (g.id=? OR (? AND g.id IN (
     SELECT gift_id FROM gift_bundles WHERE bundle_id=(SELECT bundle_id FROM gift_bundles WHERE gift_id=?)
   ))) ORDER BY o.position IS NULL,o.position,g.id
 ) GROUP BY recipient`, list, user.Username, action, list, id, wholeBundle, id)
	return err
}

const historyPage = 100

// giftHistory sends the newest changes, or those before the id in "before".
func (a *app) giftHistory(w http.ResponseWriter, r *http.Request, tx *sql.Tx, list, owner int64, user account) {
	var before int64
	if value := r.URL.Query().Get("before"); value != "" {
		id, err := strconv.ParseInt(value, 10, 64)
		if err != nil || id <= 0 {
			problem(w, 400, "Unknown place in the history")
			return
		}
		before = id
	}
	events, err := listHistory(tx, list, before, historyPage)
	result(w, events, err)
}

// listHistory reads newest first. A before of 0 starts at the newest, a limit of -1 reads all.
func listHistory(tx *sql.Tx, list, before int64, limit int) ([]giftEvent, error) {
	rows, err := tx.Query(`SELECT id,actor,action,recipient,items,created FROM gift_history
 WHERE list_id=? AND (?=0 OR id<?) ORDER BY id DESC LIMIT ?`, list, before, before, limit)
	return collect(rows, err, func(row *sql.Rows, e *giftEvent) error {
		return row.Scan(&e.ID, &e.Actor, &e.Action, &e.Recipient, &e.Items, &e.Created)
	})
}
