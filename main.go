package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/lib/pq"
	sdk "github.com/nginxui/plugin-sdk-go"
	_ "modernc.org/sqlite"
)

type PluginConfig struct {
	DefaultDriver       string `json:"default_driver"`
	DefaultRootPassword string `json:"default_root_password"`
	SqliteDir           string `json:"sqlite_dir"`
	AllowWriteQueries   bool   `json:"allow_write_queries"`
}

type ConnectionProfile struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Driver   string `json:"driver"` // mysql | postgres | sqlite
	Host     string `json:"host"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	Password string `json:"password"`
	Database string `json:"database"`
}

type DatabaseManagerPlugin struct {
	mu     sync.RWMutex
	config PluginConfig
}

var validIdentifier = regexp.MustCompile(`^[a-zA-Z0-9_.-]+$`)

func NewDatabaseManagerPlugin() *DatabaseManagerPlugin {
	cfg := PluginConfig{
		DefaultDriver:     "mysql",
		SqliteDir:         "/var/www",
		AllowWriteQueries: true,
	}

	if rawCfg := os.Getenv("NGINX_UI_PLUGIN_CONFIG"); rawCfg != "" {
		_ = json.Unmarshal([]byte(rawCfg), &cfg)
	}
	if strings.TrimSpace(cfg.SqliteDir) == "" {
		cfg.SqliteDir = "/var/www"
	}
	cfg.SqliteDir = filepath.Clean(cfg.SqliteDir)

	p := &DatabaseManagerPlugin{config: cfg}
	p.loadSavedConfig()
	return p
}

func (p *DatabaseManagerPlugin) dataFile(name string) string {
	dataDir := os.Getenv("NGINX_UI_PLUGIN_DATA_DIR")
	if dataDir == "" {
		dataDir = "."
	}
	return filepath.Join(dataDir, name)
}

func (p *DatabaseManagerPlugin) loadSavedConfig() {
	if data, err := os.ReadFile(p.dataFile("config.json")); err == nil {
		p.mu.Lock()
		_ = json.Unmarshal(data, &p.config)
		p.mu.Unlock()
	}
}

func (p *DatabaseManagerPlugin) applySettings(raw map[string]any) {
	if raw == nil {
		return
	}
	p.mu.Lock()
	if drv, ok := raw["default_driver"].(string); ok && strings.TrimSpace(drv) != "" {
		p.config.DefaultDriver = drv
	}
	if pwd, ok := raw["default_root_password"].(string); ok {
		p.config.DefaultRootPassword = pwd
	}
	if dir, ok := raw["sqlite_dir"].(string); ok && strings.TrimSpace(dir) != "" {
		p.config.SqliteDir = filepath.Clean(dir)
	}
	if allow, ok := raw["allow_write_queries"].(bool); ok {
		p.config.AllowWriteQueries = allow
	}
	cfgCopy := p.config
	p.mu.Unlock()

	if bytes, err := json.MarshalIndent(cfgCopy, "", "  "); err == nil {
		_ = os.WriteFile(p.dataFile("config.json"), bytes, 0600)
	}
}

func (p *DatabaseManagerPlugin) getConfig() PluginConfig {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.config
}

// ---------- Connection Profiles Storage ----------

func (p *DatabaseManagerPlugin) loadProfiles() ([]ConnectionProfile, error) {
	data, err := os.ReadFile(p.dataFile("connections.json"))
	if os.IsNotExist(err) {
		return []ConnectionProfile{}, nil
	}
	if err != nil {
		return nil, err
	}
	var profiles []ConnectionProfile
	err = json.Unmarshal(data, &profiles)
	return profiles, err
}

func (p *DatabaseManagerPlugin) saveProfiles(profiles []ConnectionProfile) error {
	bytes, err := json.MarshalIndent(profiles, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p.dataFile("connections.json"), bytes, 0600)
}

func (p *DatabaseManagerPlugin) findProfile(id string) (*ConnectionProfile, error) {
	profiles, err := p.loadProfiles()
	if err != nil {
		return nil, err
	}
	for _, prof := range profiles {
		if prof.ID == id {
			return &prof, nil
		}
	}
	return nil, errors.New("connection profile not found")
}

// ---------- Database Connection Builder ----------

func (p *DatabaseManagerPlugin) openDB(prof ConnectionProfile, overrideDB string) (*sql.DB, string, error) {
	cfg := p.getConfig()
	password := prof.Password
	if password == "" && cfg.DefaultRootPassword != "" {
		password = cfg.DefaultRootPassword
	}

	targetDB := prof.Database
	if overrideDB != "" {
		targetDB = overrideDB
	}

	switch prof.Driver {
	case "mysql":
		port := prof.Port
		if port == 0 {
			port = 3306
		}
		dsn := fmt.Sprintf("%s:%s@tcp(%s:%d)/%s?parseTime=true&timeout=10s",
			prof.User, password, prof.Host, port, targetDB)
		db, err := sql.Open("mysql", dsn)
		return db, "mysql", err

	case "postgres":
		port := prof.Port
		if port == 0 {
			port = 5432
		}
		if targetDB == "" {
			targetDB = "postgres"
		}
		dsn := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable connect_timeout=10",
			prof.Host, port, prof.User, password, targetDB)
		db, err := sql.Open("postgres", dsn)
		return db, "postgres", err

	case "sqlite":
		baseAbs, _ := filepath.Abs(cfg.SqliteDir)
		cleanReq := filepath.Clean("/" + targetDB)
		targetAbs := filepath.Join(baseAbs, cleanReq)

		rel, err := filepath.Rel(baseAbs, targetAbs)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, "", errors.New("access denied: sqlite path is outside sqlite_dir")
		}
		db, err := sql.Open("sqlite", targetAbs)
		return db, "sqlite", err

	default:
		return nil, "", fmt.Errorf("unsupported driver: %s", prof.Driver)
	}
}

func quoteIdent(driver, ident string) (string, error) {
	if !validIdentifier.MatchString(ident) {
		return "", fmt.Errorf("invalid identifier: %s", ident)
	}
	if driver == "postgres" {
		return `"` + ident + `"`, nil
	}
	return "`" + ident + "`", nil
}

func escapeSQLString(val string) string {
	return strings.ReplaceAll(val, "'", "''")
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func isReadOnlyQuery(query string) bool {
	trimmed := strings.TrimSpace(strings.ToUpper(query))
	readPrefixes := []string{"SELECT", "SHOW", "DESCRIBE", "DESC", "EXPLAIN", "PRAGMA", "WITH"}
	for _, prefix := range readPrefixes {
		if strings.HasPrefix(trimmed, prefix) {
			return true
		}
	}
	return false
}

// ---------- HTTP Handlers ----------

func (p *DatabaseManagerPlugin) HTTPHandler() http.Handler {
	mux := http.NewServeMux()

	// 1. GET CONFIG & PROFILES
	mux.HandleFunc("GET /connections", func(w http.ResponseWriter, r *http.Request) {
		profiles, err := p.loadProfiles()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		cfg := p.getConfig()
		sanitized := make([]ConnectionProfile, len(profiles))
		for i, prof := range profiles {
			prof.Password = ""
			sanitized[i] = prof
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"config": map[string]any{
				"default_driver":       cfg.DefaultDriver,
				"has_default_password": cfg.DefaultRootPassword != "",
				"sqlite_dir":           cfg.SqliteDir,
				"allow_write_queries":  cfg.AllowWriteQueries,
			},
			"connections": sanitized,
		})
	})

	// 2. TEST CONNECTION (menggunakan default_root_password jika password kosong)
	mux.HandleFunc("POST /connections/test", func(w http.ResponseWriter, r *http.Request) {
		var prof ConnectionProfile
		if err := json.NewDecoder(r.Body).Decode(&prof); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
			return
		}
		db, _, err := p.openDB(prof, "")
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		defer db.Close()

		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		if err := db.PingContext(ctx); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"success": true})
	})

	// 3. SAVE CONNECTION PROFILE
	mux.HandleFunc("POST /connections", func(w http.ResponseWriter, r *http.Request) {
		var prof ConnectionProfile
		if err := json.NewDecoder(r.Body).Decode(&prof); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
			return
		}
		if prof.Name == "" || prof.Driver == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name and driver are required"})
			return
		}

		// Jika password dikosongkan, isi dengan default_root_password dari settings_schema
		if prof.Password == "" && p.getConfig().DefaultRootPassword != "" {
			prof.Password = p.getConfig().DefaultRootPassword
		}

		profiles, _ := p.loadProfiles()
		if prof.ID == "" {
			prof.ID = fmt.Sprintf("conn_%d", time.Now().UnixNano())
			profiles = append(profiles, prof)
		} else {
			updated := false
			for i := range profiles {
				if profiles[i].ID == prof.ID {
					if prof.Password == "" {
						prof.Password = profiles[i].Password
					}
					profiles[i] = prof
					updated = true
					break
				}
			}
			if !updated {
				profiles = append(profiles, prof)
			}
		}

		if err := p.saveProfiles(profiles); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "id": prof.ID})
	})

	// 4. DELETE CONNECTION PROFILE
	mux.HandleFunc("DELETE /connections", func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("id")
		profiles, _ := p.loadProfiles()
		filtered := make([]ConnectionProfile, 0, len(profiles))
		for _, prof := range profiles {
			if prof.ID != id {
				filtered = append(filtered, prof)
			}
		}
		_ = p.saveProfiles(filtered)
		writeJSON(w, http.StatusOK, map[string]bool{"success": true})
	})

	// 5. LIST DATABASES
	mux.HandleFunc("GET /databases", func(w http.ResponseWriter, r *http.Request) {
		prof, err := p.findProfile(r.URL.Query().Get("connection_id"))
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		if prof.Driver == "sqlite" {
			writeJSON(w, http.StatusOK, map[string]any{"databases": []string{prof.Database}})
			return
		}

		db, driver, err := p.openDB(*prof, "")
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		defer db.Close()

		query := "SHOW DATABASES"
		if driver == "postgres" {
			query = "SELECT datname FROM pg_database WHERE datistemplate = false ORDER BY datname"
		}

		rows, err := db.QueryContext(r.Context(), query)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		defer rows.Close()

		dbs := make([]string, 0)
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err == nil {
				dbs = append(dbs, name)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"databases": dbs})
	})

	// 6. CREATE DATABASE
	mux.HandleFunc("POST /databases", func(w http.ResponseWriter, r *http.Request) {
		if !p.getConfig().AllowWriteQueries {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "write queries are disabled"})
			return
		}
		var body struct {
			ConnectionID string `json:"connection_id"`
			Name         string `json:"name"`
			Charset      string `json:"charset"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
			return
		}

		prof, err := p.findProfile(body.ConnectionID)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}

		quotedName, err := quoteIdent(prof.Driver, strings.TrimSpace(body.Name))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}

		db, driver, err := p.openDB(*prof, "")
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		defer db.Close()

		var stmt string
		if driver == "mysql" {
			charset := "utf8mb4"
			if validIdentifier.MatchString(body.Charset) {
				charset = body.Charset
			}
			stmt = fmt.Sprintf("CREATE DATABASE %s CHARACTER SET %s", quotedName, charset)
		} else if driver == "postgres" {
			stmt = fmt.Sprintf("CREATE DATABASE %s", quotedName)
		} else {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "SQLite databases are created automatically when opening a file"})
			return
		}

		if _, err := db.ExecContext(r.Context(), stmt); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"success": true})
	})

	// 7. DROP DATABASE
	mux.HandleFunc("DELETE /databases", func(w http.ResponseWriter, r *http.Request) {
		if !p.getConfig().AllowWriteQueries {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "write queries are disabled"})
			return
		}
		prof, err := p.findProfile(r.URL.Query().Get("connection_id"))
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		dbName := strings.TrimSpace(r.URL.Query().Get("name"))
		protected := map[string]bool{"mysql": true, "information_schema": true, "performance_schema": true, "sys": true, "postgres": true}
		if protected[strings.ToLower(dbName)] {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "system database cannot be dropped"})
			return
		}

		quotedName, err := quoteIdent(prof.Driver, dbName)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}

		db, _, err := p.openDB(*prof, "")
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		defer db.Close()

		if _, err := db.ExecContext(r.Context(), fmt.Sprintf("DROP DATABASE %s", quotedName)); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"success": true})
	})

	// 8. LIST USERS
	mux.HandleFunc("GET /users", func(w http.ResponseWriter, r *http.Request) {
		prof, err := p.findProfile(r.URL.Query().Get("connection_id"))
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		if prof.Driver == "sqlite" {
			writeJSON(w, http.StatusOK, map[string]any{"users": []any{}})
			return
		}

		db, driver, err := p.openDB(*prof, "")
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		defer db.Close()

		type DbUser struct {
			Username string `json:"username"`
			Host     string `json:"host"`
		}
		users := make([]DbUser, 0)

		if driver == "mysql" {
			rows, err := db.QueryContext(r.Context(), "SELECT User, Host FROM mysql.user WHERE User != '' ORDER BY User")
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			defer rows.Close()
			for rows.Next() {
				var u DbUser
				if err := rows.Scan(&u.Username, &u.Host); err == nil {
					users = append(users, u)
				}
			}
		} else if driver == "postgres" {
			rows, err := db.QueryContext(r.Context(), "SELECT rolname FROM pg_roles WHERE rolcanlogin = true ORDER BY rolname")
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			defer rows.Close()
			for rows.Next() {
				var name string
				if err := rows.Scan(&name); err == nil {
					users = append(users, DbUser{Username: name, Host: "*"})
				}
			}
		}

		writeJSON(w, http.StatusOK, map[string]any{"users": users})
	})

	// 9. CREATE USER
	mux.HandleFunc("POST /users", func(w http.ResponseWriter, r *http.Request) {
		if !p.getConfig().AllowWriteQueries {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "write queries are disabled"})
			return
		}
		var body struct {
			ConnectionID string `json:"connection_id"`
			Username     string `json:"username"`
			Host         string `json:"host"`
			Password     string `json:"password"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
			return
		}

		username := strings.TrimSpace(body.Username)
		if !validIdentifier.MatchString(username) || body.Password == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "valid username and password are required"})
			return
		}

		prof, err := p.findProfile(body.ConnectionID)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}

		db, driver, err := p.openDB(*prof, "")
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		defer db.Close()

		var stmt string
		if driver == "mysql" {
			host := strings.TrimSpace(body.Host)
			if host == "" {
				host = "%"
			}
			stmt = fmt.Sprintf("CREATE USER '%s'@'%s' IDENTIFIED BY '%s'",
				escapeSQLString(username), escapeSQLString(host), escapeSQLString(body.Password))
		} else if driver == "postgres" {
			quotedUser, _ := quoteIdent("postgres", username)
			stmt = fmt.Sprintf("CREATE USER %s WITH PASSWORD '%s'",
				quotedUser, escapeSQLString(body.Password))
		} else {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "SQLite does not support user management"})
			return
		}

		if _, err := db.ExecContext(r.Context(), stmt); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"success": true})
	})

	// 10. DROP USER
	mux.HandleFunc("DELETE /users", func(w http.ResponseWriter, r *http.Request) {
		if !p.getConfig().AllowWriteQueries {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "write queries are disabled"})
			return
		}
		prof, err := p.findProfile(r.URL.Query().Get("connection_id"))
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		username := strings.TrimSpace(r.URL.Query().Get("username"))
		host := strings.TrimSpace(r.URL.Query().Get("host"))
		if host == "" {
			host = "%"
		}
		if username == "root" || username == "postgres" || !validIdentifier.MatchString(username) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "invalid or protected user"})
			return
		}

		db, driver, err := p.openDB(*prof, "")
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		defer db.Close()

		var stmt string
		if driver == "mysql" {
			stmt = fmt.Sprintf("DROP USER '%s'@'%s'", escapeSQLString(username), escapeSQLString(host))
		} else if driver == "postgres" {
			quotedUser, _ := quoteIdent("postgres", username)
			stmt = fmt.Sprintf("DROP USER %s", quotedUser)
		}

		if _, err := db.ExecContext(r.Context(), stmt); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"success": true})
	})

	// 11. ASSIGN / REVOKE PERMISSIONS
	mux.HandleFunc("POST /permissions", func(w http.ResponseWriter, r *http.Request) {
		if !p.getConfig().AllowWriteQueries {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "write queries are disabled"})
			return
		}
		var body struct {
			ConnectionID string `json:"connection_id"`
			Action       string `json:"action"` // grant | revoke
			Username     string `json:"username"`
			Host         string `json:"host"`
			Database     string `json:"database"`
			Privileges   string `json:"privileges"` // ALL PRIVILEGES | READ_WRITE | READ_ONLY
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
			return
		}

		prof, err := p.findProfile(body.ConnectionID)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		quotedDB, err := quoteIdent(prof.Driver, strings.TrimSpace(body.Database))
		if err != nil || !validIdentifier.MatchString(body.Username) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid database or username"})
			return
		}

		db, driver, err := p.openDB(*prof, "")
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		defer db.Close()

		var stmt string
		if driver == "mysql" {
			host := strings.TrimSpace(body.Host)
			if host == "" {
				host = "%"
			}
			priv := "ALL PRIVILEGES"
			switch body.Privileges {
			case "READ_ONLY":
				priv = "SELECT"
			case "READ_WRITE":
				priv = "SELECT, INSERT, UPDATE, DELETE, CREATE, ALTER, INDEX"
			}

			if body.Action == "revoke" {
				stmt = fmt.Sprintf("REVOKE %s ON %s.* FROM '%s'@'%s'",
					priv, quotedDB, escapeSQLString(body.Username), escapeSQLString(host))
			} else {
				stmt = fmt.Sprintf("GRANT %s ON %s.* TO '%s'@'%s'",
					priv, quotedDB, escapeSQLString(body.Username), escapeSQLString(host))
			}
			if _, err := db.ExecContext(r.Context(), stmt); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			_, _ = db.ExecContext(r.Context(), "FLUSH PRIVILEGES")
		} else if driver == "postgres" {
			quotedUser, _ := quoteIdent("postgres", body.Username)
			if body.Action == "revoke" {
				stmt = fmt.Sprintf("REVOKE ALL PRIVILEGES ON DATABASE %s FROM %s", quotedDB, quotedUser)
			} else {
				stmt = fmt.Sprintf("GRANT ALL PRIVILEGES ON DATABASE %s TO %s", quotedDB, quotedUser)
			}
			if _, err := db.ExecContext(r.Context(), stmt); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
		}

		writeJSON(w, http.StatusOK, map[string]bool{"success": true})
	})

	// 12. LIST TABLES (mendukung parameter ?database=... opsional)
	mux.HandleFunc("GET /tables", func(w http.ResponseWriter, r *http.Request) {
		connID := r.URL.Query().Get("connection_id")
		overrideDB := r.URL.Query().Get("database")
		prof, err := p.findProfile(connID)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}

		db, driver, err := p.openDB(*prof, overrideDB)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		defer db.Close()

		var query string
		switch driver {
		case "mysql":
			query = "SHOW TABLES"
		case "postgres":
			query = "SELECT table_name FROM information_schema.tables WHERE table_schema = 'public' ORDER BY table_name"
		case "sqlite":
			query = "SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name"
		}

		rows, err := db.QueryContext(r.Context(), query)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		defer rows.Close()

		tables := make([]string, 0)
		for rows.Next() {
			var tbl string
			if err := rows.Scan(&tbl); err == nil {
				tables = append(tables, tbl)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"tables": tables})
	})

	// 13. EXECUTE SQL QUERY
	mux.HandleFunc("POST /query", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ConnectionID string `json:"connection_id"`
			Database     string `json:"database"`
			SQL          string `json:"sql"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
			return
		}

		queryStr := strings.TrimSpace(body.SQL)
		if queryStr == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "SQL query cannot be empty"})
			return
		}

		if !p.getConfig().AllowWriteQueries && !isReadOnlyQuery(queryStr) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "write/DDL queries are disabled in plugin settings"})
			return
		}

		prof, err := p.findProfile(body.ConnectionID)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}

		db, _, err := p.openDB(*prof, body.Database)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		defer db.Close()

		start := time.Now()
		if isReadOnlyQuery(queryStr) {
			rows, err := db.QueryContext(r.Context(), queryStr)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			defer rows.Close()

			cols, err := rows.Columns()
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}

			resultRows := make([]map[string]any, 0)
			for rows.Next() {
				if len(resultRows) >= 500 {
					break
				}
				vals := make([]any, len(cols))
				ptrs := make([]any, len(cols))
				for i := range vals {
					ptrs[i] = &vals[i]
				}
				if err := rows.Scan(ptrs...); err != nil {
					continue
				}
				rowMap := make(map[string]any, len(cols))
				for i, col := range cols {
					if b, ok := vals[i].([]byte); ok {
						rowMap[col] = string(b)
					} else {
						rowMap[col] = vals[i]
					}
				}
				resultRows = append(resultRows, rowMap)
			}

			writeJSON(w, http.StatusOK, map[string]any{
				"type":        "select",
				"columns":     cols,
				"rows":        resultRows,
				"duration_ms": time.Since(start).Milliseconds(),
			})
			return
		}

		res, err := db.ExecContext(r.Context(), queryStr)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		affected, _ := res.RowsAffected()
		writeJSON(w, http.StatusOK, map[string]any{
			"type":          "exec",
			"rows_affected": affected,
			"duration_ms":   time.Since(start).Milliseconds(),
		})
	})

	return mux
}

func main() {
	plugin := NewDatabaseManagerPlugin()
	sdk.Serve(sdk.Plugin{
		HTTP: plugin.HTTPHandler(),
		Configure: func(ctx context.Context, settings map[string]any) error {
			plugin.applySettings(settings)
			return nil
		},
	})
}
