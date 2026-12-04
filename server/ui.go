package main

import (
	"database/sql"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const pageSize = 100

type visitRow struct {
	Key   string
	URL   string
	Title string
	At    int64
	Count int
}

func (v visitRow) Clock() string { return time.UnixMilli(v.At).Format("15:04:05") }
func (v visitRow) Short() string { return time.UnixMilli(v.At).Format("2 Jan 2006") }
func (v visitRow) Host() string {
	u, err := url.Parse(v.URL)
	if err != nil || u.Host == "" {
		return v.URL
	}
	return u.Host
}

type day struct {
	Label string
	Rows  []visitRow
}

type deviceRow struct {
	ID       int64
	Name     string
	Active   bool
	LastSeen string
	Ext      string
	Count    int
}

func (a *app) render(w http.ResponseWriter, page string, data map[string]any) {
	data["Nav"] = page != "login"
	data["Page"] = page
	if err := a.pages[page].ExecuteTemplate(w, "layout", data); err != nil {
		slog.Error("render", "page", page, "err", err)
	}
}

func parseTerms(q string) (match string, short []string) {
	var phrases []string
	for _, t := range strings.Fields(q) {
		if utf8.RuneCountInString(t) >= 3 {
			phrases = append(phrases, `"`+strings.ReplaceAll(t, `"`, `""`)+`"`)
		} else {
			short = append(short, t)
		}
	}
	return strings.Join(phrases, " "), short
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

func parseCursor(before string) (at int64, rest string, ok bool) {
	text, rest, found := strings.Cut(before, ":")
	at, err := strconv.ParseInt(text, 10, 64)
	return at, rest, found && err == nil
}

func (a *app) listVisits(before string, limit int) ([]visitRow, error) {
	query := "SELECT id, url, title, visited_at FROM visits"
	var args []any
	if at, rest, ok := parseCursor(before); ok {
		id, _ := strconv.ParseInt(rest, 10, 64)
		query += " WHERE visited_at < ? OR (visited_at = ? AND id < ?)"
		args = append(args, at, at, id)
	}
	query += " ORDER BY visited_at DESC, id DESC LIMIT ?"
	args = append(args, limit+1)
	rows, err := a.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []visitRow
	for rows.Next() {
		var v visitRow
		var id int64
		if err := rows.Scan(&id, &v.URL, &v.Title, &v.At); err != nil {
			return nil, err
		}
		v.Key = strconv.FormatInt(id, 10)
		out = append(out, v)
	}
	return out, rows.Err()
}

func (a *app) searchVisits(q, before string, limit int) ([]visitRow, error) {
	match, short := parseTerms(q)
	var conds []string
	var args []any
	if match != "" {
		conds = append(conds, "id IN (SELECT rowid FROM visits_fts WHERE visits_fts MATCH ?)")
		args = append(args, match)
	}
	for _, t := range short {
		like := "%" + escapeLike(t) + "%"
		conds = append(conds, `(url LIKE ? ESCAPE '\' OR title LIKE ? ESCAPE '\')`)
		args = append(args, like, like)
	}
	if len(conds) == 0 {
		return nil, nil
	}
	query := "SELECT url, title, max(visited_at) AS last, count(*) FROM visits WHERE " + strings.Join(conds, " AND ") + " GROUP BY url"
	if at, rest, ok := parseCursor(before); ok {
		query += " HAVING last < ? OR (last = ? AND url < ?)"
		args = append(args, at, at, rest)
	}
	query += " ORDER BY last DESC, url DESC LIMIT ?"
	args = append(args, limit+1)
	rows, err := a.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []visitRow
	for rows.Next() {
		var v visitRow
		if err := rows.Scan(&v.URL, &v.Title, &v.At, &v.Count); err != nil {
			return nil, err
		}
		v.Key = v.URL
		out = append(out, v)
	}
	return out, rows.Err()
}

func groupDays(rows []visitRow) []day {
	var days []day
	for _, r := range rows {
		t := time.UnixMilli(r.At)
		label := t.Format("Monday, 2 January 2006")
		switch t.Format("2006-01-02") {
		case time.Now().Format("2006-01-02"):
			label = "Today"
		case time.Now().AddDate(0, 0, -1).Format("2006-01-02"):
			label = "Yesterday"
		}
		if len(days) == 0 || days[len(days)-1].Label != label {
			days = append(days, day{Label: label})
		}
		d := &days[len(days)-1]
		d.Rows = append(d.Rows, r)
	}
	return days
}

func (a *app) history(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	before := r.URL.Query().Get("before")
	var rows []visitRow
	var err error
	if q == "" {
		rows, err = a.listVisits(before, pageSize)
	} else {
		rows, err = a.searchVisits(q, before, pageSize)
	}
	if err != nil {
		slog.Error("history", "err", err)
		http.Error(w, "server error", http.StatusInternalServerError)
		return
	}
	next := ""
	if len(rows) > pageSize {
		rows = rows[:pageSize]
		last := rows[len(rows)-1]
		next = fmt.Sprintf("%d:%s", last.At, last.Key)
	}
	data := map[string]any{"Q": q, "Next": next, "Search": q != ""}
	if q == "" {
		data["Days"] = groupDays(rows)
	} else {
		data["Rows"] = rows
	}
	a.render(w, "history", data)
}

func (a *app) deviceList() ([]deviceRow, error) {
	rows, err := a.db.Query(`SELECT d.id, d.name, d.token_hash IS NOT NULL, d.last_seen, d.ext_version,
		(SELECT count(*) FROM visits WHERE device_id = d.id) FROM devices d ORDER BY d.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []deviceRow
	for rows.Next() {
		var d deviceRow
		var seen sql.NullInt64
		var ext sql.NullString
		if err := rows.Scan(&d.ID, &d.Name, &d.Active, &seen, &ext, &d.Count); err != nil {
			return nil, err
		}
		if seen.Valid {
			d.LastSeen = time.UnixMilli(seen.Int64).Format("2006-01-02 15:04")
		}
		d.Ext = ext.String
		out = append(out, d)
	}
	return out, rows.Err()
}

func (a *app) renderDevices(w http.ResponseWriter, extra map[string]any) {
	list, err := a.deviceList()
	if err != nil {
		slog.Error("devices", "err", err)
		http.Error(w, "server error", http.StatusInternalServerError)
		return
	}
	extra["Devices"] = list
	a.render(w, "devices", extra)
}

func (a *app) devices(w http.ResponseWriter, r *http.Request) {
	a.renderDevices(w, map[string]any{})
}

func (a *app) createDevice(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		http.Redirect(w, r, "/devices", http.StatusSeeOther)
		return
	}
	token := newToken()
	_, err := a.db.Exec("INSERT INTO devices (name, token_hash, created_at) VALUES (?, ?, ?)", name, tokenHash(token), time.Now().UnixMilli())
	if err != nil {
		a.renderDevices(w, map[string]any{"Error": "A device with that name already exists."})
		return
	}
	a.renderDevices(w, map[string]any{"Token": token, "TokenFor": name})
}

func (a *app) regenerateToken(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	token := newToken()
	var name string
	err := a.db.QueryRow("UPDATE devices SET token_hash = ? WHERE id = ? RETURNING name", tokenHash(token), id).Scan(&name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	a.renderDevices(w, map[string]any{"Token": token, "TokenFor": name})
}

func (a *app) revokeToken(w http.ResponseWriter, r *http.Request) {
	a.db.Exec("UPDATE devices SET token_hash = NULL WHERE id = ?", r.PathValue("id"))
	http.Redirect(w, r, "/devices", http.StatusSeeOther)
}

func (a *app) deletePage(w http.ResponseWriter, r *http.Request) {
	url := r.URL.Query().Get("url")
	var n int
	a.db.QueryRow("SELECT count(*) FROM visits WHERE url = ?", url).Scan(&n)
	a.render(w, "delete", map[string]any{"URL": url, "Count": n})
}

func (a *app) deleteURL(w http.ResponseWriter, r *http.Request) {
	if _, err := a.db.Exec("DELETE FROM visits WHERE url = ?", r.FormValue("url")); err != nil {
		slog.Error("delete", "err", err)
		http.Error(w, "server error", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
