// Package config mengelola konfigurasi aplikasi yang disimpan di SQLite.
// Semua service membaca config dari file ini.
package config

import (
	"database/sql"
	"fmt"
	"os"
	"strings"
	"sync"

	_ "modernc.org/sqlite" // driver SQLite tanpa CGO
)

// AppDir adalah direktori root aplikasi.
//
// Prioritas resolusi (dari tertinggi ke terendah):
//  1. Env APP_DIR  → override eksplisit, berlaku di semua environment
//  2. /.dockerenv  → auto-detect Docker container → gunakan /app
//  3. os.Getwd()   → lokal (go run . / binary di project dir)
//
// Contoh lokal  : jalankan `go run .` dari root project, APP_DIR tidak perlu di-set
// Contoh Docker : tidak perlu set APP_DIR, otomatis terdeteksi → /app
// Contoh custom : APP_DIR=/data/gomit ./gomit
var AppDir = func() string {
	// 1. Override eksplisit
	if d := os.Getenv("APP_DIR"); d != "" {
		return d
	}
	// 2. Auto-detect Docker
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return "/app"
	}
	// 3. Lokal: gunakan working directory saat binary dijalankan
	if wd, err := os.Getwd(); err == nil {
		return wd
	}
	return "."
}()

var (
	// ConfigDir adalah direktori penyimpanan file konfigurasi
	ConfigDir = AppDir + "/config"
	// ConfigDBPath adalah path lengkap ke file database SQLite
	ConfigDBPath = AppDir + "/config/config.db"
)

// mu melindungi akses konkuren ke config DB
var mu sync.Mutex

// ValidFields daftar field yang diizinkan untuk diupdate melalui API
var ValidFields = map[string]bool{
	"port_number_app": true, "port_number_log": true, "timezone": true,
	"db_host": true, "db_port": true, "db_name": true, "db_user": true, "db_password": true,
	"klhk_status": true, "klhk_api_url": true, "klhk_token_url": true, "klhk_uid": true,
	"klhk_fields": true, "klhk_max_dup_retry": true, "klhk_target_minute": true,
	"has_status": true, "has_api_url": true, "has_token_api": true, "has_fields": true,
	"has_logs_api_url": true, "has_logs_token_api": true,
	"parameters": true, "gap_web": true, "web_title": true, "web_name": true,
	"device_id": true, "location_name": true, "software_version": true,
	"geo_latitude": true, "geo_longitude": true,
	"web_username": true, "web_password": true,
}

// defaultValues berisi semua nilai default konfigurasi aplikasi
var defaultValues = map[string]string{
	"port_number_app":    "5010",
	"port_number_log":    "3000",
	"timezone":           "Asia/Jakarta",
	"db_host":            "127.0.0.1",
	"db_port":            "3306",
	"db_name":            "logix",
	"db_user":            "logix",
	"db_password":        "logix",
	"klhk_status":        "inactive",
	"klhk_api_url":       "https://sparing.comi/send-hourly",
	"klhk_token_url":     "https://sparing.com/example-token",
	"klhk_uid":           "",
	"klhk_fields":        "datetime,pH,cod,tss,nh3n,flow",
	"klhk_max_dup_retry": "3",
	"klhk_target_minute": "5,10,15",
	"has_status":         "inactive",
	"has_api_url":        "https://api.has.com/api/v1/data",
	"has_token_api":      "",
	"has_fields":         "datetime,pH,cod,tss,nh3n,flow,wtemp,orp,turb,tds,conduct,do,depth,bod,wpress",
	"has_logs_api_url":   "https://api.has.com/api/v1/logs",
	"has_logs_token_api": "",
	"parameters":         "pH,cod,tss,nh3n,flow,wtemp,orp,turb,tds,conduct,do,depth,bod,wpress",
	"gap_web":            "3",
	"web_title":          "WQMS",
	"web_name":           "Water Quality Monitoring System",
	"device_id":          "HSP-xxxxxx",
	"location_name":      "PT Environ Teknologi Indonesia",
	"software_version":   "1.0.0",
	"geo_latitude":       "-6.5224399",
	"geo_longitude":      "106.8384747",
	// Kredensial login web dashboard (WAJIB diganti sebelum deploy)
	"web_username": "admin",
	"web_password": "admin",
}

// allColumns urutan kolom di tabel config (untuk INSERT)
var allColumns = []string{
	"port_number_app", "port_number_log", "timezone",
	"db_host", "db_port", "db_name", "db_user", "db_password",
	"klhk_status", "klhk_api_url", "klhk_token_url", "klhk_uid",
	"klhk_fields", "klhk_max_dup_retry", "klhk_target_minute",
	"has_status", "has_api_url", "has_token_api", "has_fields",
	"has_logs_api_url", "has_logs_token_api",
	"parameters", "gap_web", "web_title", "web_name",
	"device_id", "location_name", "software_version",
	"geo_latitude", "geo_longitude",
	"web_username", "web_password",
}

// ensureDefault memastikan tabel config ada dan berisi nilai default jika belum ada
func ensureDefault(db *sql.DB) error {
	createSQL := `CREATE TABLE IF NOT EXISTS config (
		id INTEGER PRIMARY KEY,
		port_number_app TEXT, port_number_log TEXT, timezone TEXT,
		db_host TEXT, db_port TEXT, db_name TEXT, db_user TEXT, db_password TEXT,
		klhk_status TEXT, klhk_api_url TEXT, klhk_token_url TEXT, klhk_uid TEXT,
		klhk_fields TEXT, klhk_max_dup_retry TEXT, klhk_target_minute TEXT,
		has_status TEXT, has_api_url TEXT, has_token_api TEXT, has_fields TEXT,
		has_logs_api_url TEXT, has_logs_token_api TEXT,
		parameters TEXT, gap_web TEXT, web_title TEXT, web_name TEXT,
		device_id TEXT, location_name TEXT, software_version TEXT,
		geo_latitude TEXT, geo_longitude TEXT,
		web_username TEXT, web_password TEXT
	)`
	if _, err := db.Exec(createSQL); err != nil {
		return fmt.Errorf("buat tabel config: %w", err)
	}

	// Migrasi: tambah kolom baru jika belum ada (untuk upgrade dari versi lama)
	for _, col := range []string{"web_username", "web_password"} {
		db.Exec(`ALTER TABLE config ADD COLUMN "` + col + `" TEXT`)
	}

	// Cek apakah baris id=1 sudah ada
	var count int
	db.QueryRow("SELECT COUNT(*) FROM config WHERE id=1").Scan(&count)
	if count > 0 {
		// Pastikan kolom baru terisi nilai default jika NULL (upgrade existing install)
		for _, col := range []string{"web_username", "web_password"} {
			db.Exec(`UPDATE config SET "`+col+`"=? WHERE id=1 AND ("`+col+`" IS NULL OR "`+col+`"='')`, defaultValues[col])
		}
		return nil
	}

	// Insert nilai default
	cols := make([]string, 0, len(allColumns))
	placeholders := make([]string, 0, len(allColumns))
	vals := make([]interface{}, 0, len(allColumns))
	for _, col := range allColumns {
		cols = append(cols, `"`+col+`"`)
		placeholders = append(placeholders, "?")
		vals = append(vals, defaultValues[col])
	}

	query := fmt.Sprintf(`INSERT INTO config (id, %s) VALUES (1, %s)`,
		strings.Join(cols, ", "), strings.Join(placeholders, ", "))
	_, err := db.Exec(query, vals...)
	return err
}

// LoadConfig membaca semua konfigurasi dari SQLite dan mengembalikan map[string]string
func LoadConfig() (map[string]string, error) {
	mu.Lock()
	defer mu.Unlock()

	os.MkdirAll(ConfigDir, 0755)

	database, err := sql.Open("sqlite", ConfigDBPath)
	if err != nil {
		return nil, fmt.Errorf("buka config DB: %w", err)
	}
	defer database.Close()

	if err := ensureDefault(database); err != nil {
		return nil, fmt.Errorf("init default config: %w", err)
	}

	rows, err := database.Query("SELECT * FROM config WHERE id=1")
	if err != nil {
		return nil, fmt.Errorf("query config: %w", err)
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}

	if !rows.Next() {
		return map[string]string{}, nil
	}

	values := make([]interface{}, len(cols))
	ptrs := make([]interface{}, len(cols))
	for i := range values {
		ptrs[i] = &values[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		return nil, err
	}

	result := make(map[string]string, len(cols))
	for i, col := range cols {
		if values[i] != nil {
			result[col] = fmt.Sprintf("%v", values[i])
		} else {
			result[col] = ""
		}
	}
	return result, nil
}

// SaveConfig menyimpan perubahan konfigurasi ke SQLite
// Hanya field yang terdaftar di ValidFields yang akan diupdate
func SaveConfig(data map[string]interface{}) error {
	mu.Lock()
	defer mu.Unlock()

	os.MkdirAll(ConfigDir, 0755)
	database, err := sql.Open("sqlite", ConfigDBPath)
	if err != nil {
		return fmt.Errorf("buka config DB: %w", err)
	}
	defer database.Close()

	for key, value := range data {
		if !ValidFields[key] {
			continue
		}
		var strVal string
		if key == "parameters" {
			// Jika parameters berupa slice, gabungkan dengan koma
			switch v := value.(type) {
			case []interface{}:
				parts := make([]string, len(v))
				for i, p := range v {
					parts[i] = fmt.Sprintf("%v", p)
				}
				strVal = strings.Join(parts, ",")
			default:
				strVal = fmt.Sprintf("%v", v)
			}
		} else {
			strVal = fmt.Sprintf("%v", value)
		}
		q := fmt.Sprintf(`UPDATE config SET "%s"=? WHERE id=1`, key)
		if _, err := database.Exec(q, strVal); err != nil {
			return fmt.Errorf("update config key %s: %w", key, err)
		}
	}
	return nil
}
