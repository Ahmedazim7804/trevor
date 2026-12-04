package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const importRange = 100000

var errUnknownFile = errors.New("This is not a Chrome History file or a Firefox places.sqlite file.")

type importResult struct {
	Read    int64
	Added   int64
	Skipped int64
	Oldest  string
	Newest  string
}

type source struct {
	from   string
	title  string
	at     string
	id     string
	filter string
}

func (a *app) importForm(w http.ResponseWriter, extra map[string]any) {
	list, err := a.deviceList()
	if err != nil {
		http.Error(w, "server error", http.StatusInternalServerError)
		return
	}
	extra["Devices"] = list
	a.render(w, "import", extra)
}

func (a *app) importPage(w http.ResponseWriter, r *http.Request) {
	a.importForm(w, map[string]any{})
}

func (a *app) importUpload(w http.ResponseWriter, r *http.Request) {
	if !a.importMu.TryLock() {
		http.Error(w, "An import is already running.", http.StatusConflict)
		return
	}
	defer a.importMu.Unlock()

	rc := http.NewResponseController(w)
	rc.SetReadDeadline(time.Time{})
	rc.SetWriteDeadline(time.Time{})
	r.Body = http.MaxBytesReader(w, r.Body, a.maxImport)

	mr, err := r.MultipartReader()
	if err != nil {
		a.importForm(w, map[string]any{"Error": "Upload a file with the form."})
		return
	}
	var deviceID int64
	var path string
	defer func() {
		if path != "" {
			os.Remove(path)
		}
	}()
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			a.importForm(w, map[string]any{"Error": "Upload failed: " + err.Error()})
			return
		}
		switch part.FormName() {
		case "device":
			b, _ := io.ReadAll(io.LimitReader(part, 32))
			deviceID, _ = strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
		case "file":
			f, err := os.CreateTemp(a.dir, "import-*.tmp")
			if err != nil {
				slog.Error("import temp file", "err", err)
				http.Error(w, "server error", http.StatusInternalServerError)
				return
			}
			path = f.Name()
			_, err = io.Copy(f, part)
			f.Close()
			if err != nil {
				a.importForm(w, map[string]any{"Error": "Upload failed: " + err.Error()})
				return
			}
		}
	}

	var exists int
	a.db.QueryRow("SELECT count(*) FROM devices WHERE id = ?", deviceID).Scan(&exists)
	if exists == 0 || path == "" {
		a.importForm(w, map[string]any{"Error": "Choose a device and a file."})
		return
	}

	res, err := a.importFile(r.Context(), path, deviceID)
	if err != nil {
		if !errors.Is(err, errUnknownFile) {
			slog.Error("import", "err", err)
		}
		a.importForm(w, map[string]any{"Error": err.Error()})
		return
	}
	slog.Info("import done", "read", res.Read, "added", res.Added)
	a.importForm(w, map[string]any{"Result": res})
}

func (a *app) importFile(ctx context.Context, path string, deviceID int64) (importResult, error) {
	var res importResult
	conn, err := a.db.Conn(ctx)
	if err != nil {
		return res, err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "ATTACH DATABASE ? AS src", "file:"+path+"?mode=ro&immutable=1"); err != nil {
		return res, errUnknownFile
	}
	defer conn.ExecContext(context.Background(), "DETACH DATABASE src")

	count := func(query string, args ...any) int64 {
		var n int64
		if err := conn.QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
			return -1
		}
		return n
	}
	hasTable := func(name string) bool {
		return count("SELECT count(*) FROM src.sqlite_master WHERE type = 'table' AND name = ?", name) > 0
	}
	hasColumn := func(table, column string) bool {
		return count("SELECT count(*) FROM pragma_table_info(?, 'src') WHERE name = ?", table, column) > 0
	}

	urls := "(u.url LIKE 'http://%' OR u.url LIKE 'https://%')"
	var s source
	var readTable string
	switch {
	case hasTable("urls") && hasTable("visits"):
		s = source{
			from:   "src.visits v JOIN src.urls u ON u.id = v.url",
			title:  "COALESCE(u.title, '')",
			at:     "((v.visit_time - 11644473600000000) / 1000)",
			id:     "v.id",
			filter: urls + " AND (v.transition & 255) NOT IN (3, 4)",
		}
		readTable = "src.visits"
		if hasColumn("visits", "originator_cache_guid") {
			s.filter += " AND COALESCE(v.originator_cache_guid, '') = ''"
		}
	case hasTable("moz_places") && hasTable("moz_historyvisits"):
		s = source{
			from:   "src.moz_historyvisits v JOIN src.moz_places u ON u.id = v.place_id",
			title:  "COALESCE(u.title, '')",
			at:     "(v.visit_date / 1000)",
			id:     "v.id",
			filter: urls + " AND v.visit_type NOT IN (4, 7, 8)",
		}
		readTable = "src.moz_historyvisits"
	default:
		return res, errUnknownFile
	}
	s.filter += " AND " + s.at + " > 0"

	res.Read = count("SELECT count(*) FROM " + readTable)
	var minID, maxID, oldest, newest int64
	err = conn.QueryRowContext(ctx, fmt.Sprintf(
		"SELECT COALESCE(min(%s), 0), COALESCE(max(%s), 0), COALESCE(min(%s), 0), COALESCE(max(%s), 0) FROM %s WHERE %s",
		s.id, s.id, s.at, s.at, s.from, s.filter)).Scan(&minID, &maxID, &oldest, &newest)
	if err != nil {
		return res, errUnknownFile
	}

	before := count("SELECT count(*) FROM main.visits")
	insert := fmt.Sprintf(`INSERT INTO main.visits (device_id, url, title, visited_at)
		SELECT ?, u.url, %s, %s FROM %s WHERE %s AND %s BETWEEN ? AND ?
		ON CONFLICT (url, visited_at) DO UPDATE SET title = excluded.title WHERE visits.title = '' AND excluded.title <> ''`,
		s.title, s.at, s.from, s.filter, s.id)
	for lo := minID; lo <= maxID && maxID > 0; lo += importRange {
		if _, err := conn.ExecContext(ctx, insert, deviceID, lo, lo+importRange-1); err != nil {
			return res, err
		}
	}
	res.Added = count("SELECT count(*) FROM main.visits") - before
	res.Skipped = res.Read - res.Added
	if maxID > 0 {
		res.Oldest = time.UnixMilli(oldest).Format("2006-01-02")
		res.Newest = time.UnixMilli(newest).Format("2006-01-02")
	}
	return res, nil
}
