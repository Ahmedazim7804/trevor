package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type deviceKey struct{}

type device struct {
	ID   int64
	Name string
}

type pushedVisit struct {
	URL       string `json:"url"`
	Title     string `json:"title"`
	VisitedAt int64  `json:"visited_at"`
}

type pushRequest struct {
	ExtVersion string        `json:"ext_version"`
	Visits     []pushedVisit `json:"visits"`
}

type pushResult struct {
	Inserted int `json:"inserted"`
	Ignored  int `json:"ignored"`
	Rejected int `json:"rejected"`
}

func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", "*")
		h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
		h.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *app) apiAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || token == "" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var d device
		err := a.db.QueryRow("SELECT id, name FROM devices WHERE token_hash = ?", tokenHash(token)).Scan(&d.ID, &d.Name)
		if err != nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), deviceKey{}, d)))
	}
}

func (a *app) whoami(w http.ResponseWriter, r *http.Request) {
	d := r.Context().Value(deviceKey{}).(device)
	json.NewEncoder(w).Encode(map[string]string{"device": d.Name})
}

func (a *app) pushVisits(w http.ResponseWriter, r *http.Request) {
	d := r.Context().Value(deviceKey{}).(device)
	var req pushRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil || len(req.Visits) > 1000 {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	res, err := a.storeVisits(d.ID, req.Visits)
	if err != nil {
		http.Error(w, "server error", http.StatusInternalServerError)
		return
	}
	a.db.Exec("UPDATE devices SET last_seen = ?, ext_version = COALESCE(NULLIF(?, ''), ext_version) WHERE id = ?", time.Now().UnixMilli(), req.ExtVersion, d.ID)
	json.NewEncoder(w).Encode(res)
}

func validVisit(v pushedVisit) bool {
	if len(v.URL) > 4096 || v.VisitedAt <= 0 || v.VisitedAt > time.Now().Add(24*time.Hour).UnixMilli() {
		return false
	}
	return strings.HasPrefix(v.URL, "http://") || strings.HasPrefix(v.URL, "https://")
}

func (a *app) storeVisits(deviceID int64, visits []pushedVisit) (pushResult, error) {
	var res pushResult
	tx, err := a.db.Begin()
	if err != nil {
		return res, err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`INSERT INTO visits (device_id, url, title, visited_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (url, visited_at) DO UPDATE SET title = excluded.title WHERE visits.title = '' AND excluded.title <> ''`)
	if err != nil {
		return res, err
	}
	defer stmt.Close()
	for _, v := range visits {
		if !validVisit(v) {
			res.Rejected++
			continue
		}
		title := v.Title
		if len(title) > 500 {
			title = strings.ToValidUTF8(title[:500], "")
		}
		r, err := stmt.Exec(deviceID, v.URL, title, v.VisitedAt)
		if err != nil {
			return res, err
		}
		if n, _ := r.RowsAffected(); n > 0 {
			res.Inserted++
		} else {
			res.Ignored++
		}
	}
	return res, tx.Commit()
}

type visitJSON struct {
	URL       string `json:"url"`
	Title     string `json:"title"`
	VisitedAt int64  `json:"visited_at"`
	Count     int    `json:"count,omitempty"`
}

func (a *app) basicAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		userOK, passOK := same(user, a.user), same(pass, a.pass)
		if !ok || !userOK || !passOK {
			time.Sleep(time.Second)
			w.Header().Set("WWW-Authenticate", `Basic realm="trevor"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

func (a *app) listAPI(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	before := r.URL.Query().Get("before")
	limit, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil || limit < 1 || limit > 1000 {
		limit = pageSize
	}
	var rows []visitRow
	if q == "" {
		rows, err = a.listVisits(before, limit)
	} else {
		rows, err = a.searchVisits(q, before, limit)
	}
	if err != nil {
		http.Error(w, "server error", http.StatusInternalServerError)
		return
	}
	next := ""
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[len(rows)-1]
		next = strconv.FormatInt(last.At, 10) + ":" + last.Key
	}
	out := make([]visitJSON, 0, len(rows))
	for _, v := range rows {
		item := visitJSON{URL: v.URL, Title: v.Title, VisitedAt: v.At}
		if q != "" {
			item.Count = v.Count
		}
		out = append(out, item)
	}
	json.NewEncoder(w).Encode(map[string]any{"visits": out, "next": next})
}
