package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"html/template"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"
)

//go:embed templates static
var assets embed.FS

type app struct {
	db        *sql.DB
	dir       string
	user      string
	pass      string
	key       []byte
	pages     map[string]*template.Template
	importMu  sync.Mutex
	maxImport int64
}

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	dir := env("DATA_DIR", "/data")
	db, err := openDB(dir)
	if err != nil {
		log.Fatal(err)
	}

	if len(os.Args) > 2 && os.Args[1] == "backup" {
		if err := backup(db, os.Args[2]); err != nil {
			log.Fatal(err)
		}
		return
	}

	user, pass := os.Getenv("TREVOR_USER"), os.Getenv("TREVOR_PASSWORD")
	if user == "" || pass == "" {
		log.Fatal("TREVOR_USER and TREVOR_PASSWORD must be set")
	}
	maxImport, err := strconv.ParseInt(env("IMPORT_MAX_BYTES", "4294967296"), 10, 64)
	if err != nil {
		log.Fatal(err)
	}
	key := sha256.Sum256([]byte("trevor-session:" + pass))

	a := &app{db: db, dir: dir, user: user, pass: pass, key: key[:], maxImport: maxImport, pages: map[string]*template.Template{}}
	for _, name := range []string{"login", "history", "devices", "import", "delete"} {
		a.pages[name] = template.Must(template.ParseFS(assets, "templates/layout.html", "templates/"+name+".html"))
	}

	srv := &http.Server{
		Addr:              env("ADDR", ":8080"),
		Handler:           logRequests(a.routes()),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	if err := srv.ListenAndServe(); err != http.ErrServerClosed {
		log.Fatal(err)
	}
	db.Close()
}

func (a *app) routes() http.Handler {
	ui := http.NewServeMux()
	ui.HandleFunc("GET /login", a.loginPage)
	ui.HandleFunc("POST /login", a.login)
	ui.HandleFunc("POST /logout", a.logout)
	ui.HandleFunc("GET /{$}", a.requireSession(a.history))
	ui.HandleFunc("GET /devices", a.requireSession(a.devices))
	ui.HandleFunc("POST /devices", a.requireSession(a.createDevice))
	ui.HandleFunc("POST /devices/{id}/token", a.requireSession(a.regenerateToken))
	ui.HandleFunc("POST /devices/{id}/revoke", a.requireSession(a.revokeToken))
	ui.HandleFunc("GET /import", a.requireSession(a.importPage))
	ui.HandleFunc("POST /import", a.requireSession(a.importUpload))
	ui.HandleFunc("GET /delete", a.requireSession(a.deletePage))
	ui.HandleFunc("POST /delete", a.requireSession(a.deleteURL))

	api := http.NewServeMux()
	api.HandleFunc("POST /api/visits", a.apiAuth(a.pushVisits))
	api.HandleFunc("GET /api/whoami", a.apiAuth(a.whoami))
	api.HandleFunc("GET /api/visits", a.basicAuth(a.listAPI))

	root := http.NewServeMux()
	root.Handle("/api/", cors(api))
	root.Handle("GET /static/", http.FileServerFS(assets))
	root.Handle("/", http.NewCrossOriginProtection().Handler(ui))
	return root
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: 200}
		next.ServeHTTP(sw, r)
		slog.Info("request", "method", r.Method, "route", r.Pattern, "status", sw.status, "ms", time.Since(start).Milliseconds())
	})
}
