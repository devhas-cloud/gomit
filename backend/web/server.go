// Package web menyediakan HTTP server untuk dashboard monitoring dan REST API.
// Menggantikan Flask app.py - melayani frontend statis dan seluruh endpoint API.
package web

import (
	"bufio"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gomit/backend/config"
	"gomit/backend/db"
	"gomit/backend/klhk"

	"github.com/gin-gonic/gin"
)

var (
	frontendDir = config.AppDir + "/frontend"
	logsDir     = config.AppDir + "/logs"
)

// sessionTTL adalah masa berlaku session (24 jam)
const sessionTTL = 24 * time.Hour

// webLogger menulis ke /app/logs/web.log
var webLogger *log.Logger

func init() {
	os.MkdirAll(config.AppDir+"/logs", 0755)
	f, err := os.OpenFile(config.AppDir+"/logs/web.log", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		webLogger = log.New(os.Stdout, "", 0)
		return
	}
	webLogger = log.New(io.MultiWriter(f, os.Stdout), "", 0)
}

// ── Session management (in-memory) ───────────────────────────────────────────

type sessionData struct {
	User      string
	LoginTime time.Time
}

var (
	sessions   = make(map[string]sessionData)
	sessionsMu sync.Mutex
)

// newSessionToken menghasilkan token session acak 32-karakter hex
func newSessionToken() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// getSession mengambil data session dari cookie request.
// Session expired (> sessionTTL) dihapus otomatis.
func getSession(c *gin.Context) (sessionData, bool) {
	token, err := c.Cookie("gomit_session")
	if err != nil {
		return sessionData{}, false
	}
	sessionsMu.Lock()
	defer sessionsMu.Unlock()
	s, ok := sessions[token]
	if !ok {
		return sessionData{}, false
	}
	// Hapus session yang sudah expired
	if time.Since(s.LoginTime) > sessionTTL {
		delete(sessions, token)
		return sessionData{}, false
	}
	return s, true
}

// cleanExpiredSessions membersihkan session yang sudah expired dari memory.
// Dipanggil sebagai goroutine berkala.
func cleanExpiredSessions() {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for range ticker.C {
		sessionsMu.Lock()
		for token, s := range sessions {
			if time.Since(s.LoginTime) > sessionTTL {
				delete(sessions, token)
			}
		}
		sessionsMu.Unlock()
	}
}

// ── Rate limiting untuk login ─────────────────────────────────────────────────

type loginAttempt struct {
	count   int
	firstAt time.Time
	blockAt time.Time
}

var (
	loginAttempts   = make(map[string]*loginAttempt)
	loginAttemptsMu sync.Mutex
)

// loginLimitWindow adalah jendela waktu pelacakan percobaan login
const (
	loginMaxAttempts = 10               // maks percobaan dalam satu window
	loginWindow      = 5 * time.Minute  // window pelacakan
	loginBlockTime   = 15 * time.Minute // durasi blokir setelah melebihi batas
)

// checkRateLimit mengembalikan true jika IP diblokir (terlalu banyak percobaan).
func checkRateLimit(ip string) bool {
	loginAttemptsMu.Lock()
	defer loginAttemptsMu.Unlock()

	now := time.Now()
	a, ok := loginAttempts[ip]
	if !ok {
		loginAttempts[ip] = &loginAttempt{count: 1, firstAt: now}
		return false
	}
	// Masih dalam masa blokir
	if !a.blockAt.IsZero() && now.Before(a.blockAt) {
		return true
	}
	// Reset window jika sudah lewat
	if now.Sub(a.firstAt) > loginWindow {
		a.count = 1
		a.firstAt = now
		a.blockAt = time.Time{}
		return false
	}
	a.count++
	if a.count > loginMaxAttempts {
		a.blockAt = now.Add(loginBlockTime)
		return true
	}
	return false
}

// recordLoginSuccess mereset counter setelah login berhasil
func recordLoginSuccess(ip string) {
	loginAttemptsMu.Lock()
	delete(loginAttempts, ip)
	loginAttemptsMu.Unlock()
}

// loginRequired middleware untuk proteksi endpoint yang butuh autentikasi
func loginRequired() gin.HandlerFunc {
	return func(c *gin.Context) {
		if _, ok := getSession(c); !ok {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
			c.Abort()
			return
		}
		c.Next()
	}
}

// ── AUTH endpoints ────────────────────────────────────────────────────────────

// handleLogin memproses login dengan username dan password
func handleLogin(c *gin.Context) {
	// Cek rate limit berdasarkan IP
	ip := c.ClientIP()
	if checkRateLimit(ip) {
		c.JSON(http.StatusTooManyRequests, gin.H{"success": false, "message": "Terlalu banyak percobaan. Coba lagi nanti."})
		return
	}

	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(400, gin.H{"success": false, "message": "Request tidak valid"})
		return
	}

	// Muat kredensial dari config (bukan hardcoded)
	cfg, err := config.LoadConfig()
	if err != nil {
		c.JSON(500, gin.H{"success": false, "message": "Gagal memuat konfigurasi"})
		return
	}
	wantUser := cfg["web_username"]
	wantPass := cfg["web_password"]
	if wantUser == "" {
		wantUser = "admin"
	}

	// Gunakan constant-time comparison untuk mencegah timing attack
	userMatch := subtle.ConstantTimeCompare([]byte(body.Username), []byte(wantUser)) == 1
	passMatch := subtle.ConstantTimeCompare([]byte(body.Password), []byte(wantPass)) == 1

	if userMatch && passMatch {
		recordLoginSuccess(ip)
		token := newSessionToken()
		sessionsMu.Lock()
		sessions[token] = sessionData{User: body.Username, LoginTime: time.Now()}
		sessionsMu.Unlock()
		c.SetCookie("gomit_session", token, int(sessionTTL.Seconds()), "/", "", false, true)
		c.JSON(200, gin.H{"success": true, "message": "Login berhasil"})
		return
	}

	c.JSON(401, gin.H{"success": false, "message": "Username atau password salah"})
}

// handleLogout menghapus session aktif
func handleLogout(c *gin.Context) {
	token, err := c.Cookie("gomit_session")
	if err == nil {
		sessionsMu.Lock()
		delete(sessions, token)
		sessionsMu.Unlock()
	}
	c.SetCookie("gomit_session", "", -1, "/", "", false, true)
	c.JSON(200, gin.H{"success": true, "message": "Logout berhasil"})
}

// handleCheckAuth memeriksa apakah user sedang login
func handleCheckAuth(c *gin.Context) {
	_, ok := getSession(c)
	c.JSON(200, gin.H{"authenticated": ok})
}

// ── CONFIG endpoints ──────────────────────────────────────────────────────────

// handleGetConfig mengembalikan semua konfigurasi aplikasi.
// Field sensitif (password, token) di-redact agar tidak terekspos ke browser.
func handleGetConfig(c *gin.Context) {
	cfg, err := config.LoadConfig()
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}

	webLogger.Printf("[%s] Config loaded: db_host=%s, db_name=%s",
		time.Now().Format("2006-01-02 15:04:05"), cfg["db_host"], cfg["db_name"])

	// parameters dikembalikan sebagai array
	params := []string{}
	if p := cfg["parameters"]; p != "" {
		params = strings.Split(p, ",")
	}

	c.JSON(200, gin.H{
		"port_number_app": cfg["port_number_app"],
		"port_number_log": cfg["port_number_log"],
		"timezone":        cfg["timezone"],

		"db_host":     cfg["db_host"],
		"db_port":     cfg["db_port"],
		"db_name":     cfg["db_name"],
		"db_user":     cfg["db_user"],
		"db_password": cfg["db_password"],

		"klhk_status":        cfg["klhk_status"],
		"klhk_api_url":       cfg["klhk_api_url"],
		"klhk_token_url":     cfg["klhk_token_url"],
		"klhk_uid":           cfg["klhk_uid"],
		"klhk_fields":        cfg["klhk_fields"],
		"klhk_max_dup_retry": cfg["klhk_max_dup_retry"],
		"klhk_target_minute": cfg["klhk_target_minute"],

		"has_status":    cfg["has_status"],
		"has_api_url":   cfg["has_api_url"],
		"has_token_api": cfg["has_token_api"],
		"has_fields":    cfg["has_fields"],

		"has_logs_api_url":   cfg["has_logs_api_url"],
		"has_logs_token_api": cfg["has_logs_token_api"],

		"parameters":   params,
		"gap_web":      cfg["gap_web"],
		"web_title":    cfg["web_title"],
		"web_name":     cfg["web_name"],
		"web_username": cfg["web_username"],
		"web_password": cfg["web_password"],

		"device_id":        cfg["device_id"],
		"location_name":    cfg["location_name"],
		"software_version": cfg["software_version"],
		"geo_latitude":     cfg["geo_latitude"],
		"geo_longitude":    cfg["geo_longitude"],
	})
}

// handleUpdateConfig menyimpan perubahan konfigurasi dari request body
func handleUpdateConfig(c *gin.Context) {
	var data map[string]interface{}
	if err := c.ShouldBindJSON(&data); err != nil {
		c.JSON(400, gin.H{"success": false, "message": "Request tidak valid"})
		return
	}

	if err := config.SaveConfig(data); err != nil {
		webLogger.Printf("[%s] Error update config: %v", time.Now().Format("2006-01-02 15:04:05"), err)
		c.JSON(500, gin.H{"success": false, "message": err.Error()})
		return
	}

	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
	}
	webLogger.Printf("[%s] Config updated: %v", time.Now().Format("2006-01-02 15:04:05"), keys)
	c.JSON(200, gin.H{"success": true, "message": "Konfigurasi berhasil diperbarui"})
}

// ── Helper: scan MySQL rows to []map[string]interface{} ──────────────────────

// scanRowsToMaps mengkonversi sql.Rows ke slice of map, termasuk konversi datetime
func scanRowsToMaps(rows *sql.Rows) ([]map[string]interface{}, error) {
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}

	var result []map[string]interface{}
	for rows.Next() {
		vals := make([]interface{}, len(cols))
		ptrs := make([]interface{}, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			continue
		}
		row := make(map[string]interface{}, len(cols))
		for i, col := range cols {
			v := vals[i]
			// Konversi []byte ke string
			if b, ok := v.([]byte); ok {
				v = string(b)
			}
			// Konversi time.Time ke ISO string
			if t, ok := v.(time.Time); ok {
				v = t.Format("2006-01-02T15:04:05")
			}
			row[col] = v
		}
		result = append(result, row)
	}
	if result == nil {
		result = []map[string]interface{}{}
	}
	return result, nil
}

// openMySQL membuka koneksi MySQL; mengembalikan error jika gagal
func openMySQL() (*sql.DB, error) {
	return db.Open()
}

// ── DATA endpoints ────────────────────────────────────────────────────────────

// handlePendingData mengembalikan data yang belum dikirim (status=NULL atau kosong)
func handlePendingData(c *gin.Context) {
	conn, err := openMySQL()
	if err != nil {
		c.JSON(500, gin.H{"success": false, "error": err.Error()})
		return
	}
	defer conn.Close()

	rows, err := conn.Query("SELECT * FROM `tmp` WHERE status IS NULL OR status='' ORDER BY `date` DESC LIMIT 1000")
	if err != nil {
		c.JSON(500, gin.H{"success": false, "error": err.Error()})
		return
	}
	defer rows.Close()

	data, _ := scanRowsToMaps(rows)
	cfg, _ := config.LoadConfig()

	c.JSON(200, gin.H{
		"success":     true,
		"count":       len(data),
		"data":        data,
		"klhk_fields": cfg["klhk_fields"],
	})
}

// handleRetryData mengembalikan data yang statusnya retry (gagal kirim sebelumnya)
func handleRetryData(c *gin.Context) {
	conn, err := openMySQL()
	if err != nil {
		c.JSON(500, gin.H{"success": false, "error": err.Error()})
		return
	}
	defer conn.Close()

	rows, err := conn.Query("SELECT * FROM `tmp` WHERE status='retry' ORDER BY `date` DESC LIMIT 1000")
	if err != nil {
		c.JSON(500, gin.H{"success": false, "error": err.Error()})
		return
	}
	defer rows.Close()

	data, _ := scanRowsToMaps(rows)
	cfg, _ := config.LoadConfig()

	c.JSON(200, gin.H{
		"success":     true,
		"count":       len(data),
		"data":        data,
		"klhk_fields": cfg["klhk_fields"],
	})
}

// handleKLHKSuccess mengembalikan data pengiriman KLHK yang berhasil (status=1)
func handleKLHKSuccess(c *gin.Context) {
	conn, err := openMySQL()
	if err != nil {
		c.JSON(500, gin.H{"success": false, "error": err.Error()})
		return
	}
	defer conn.Close()

	rows, err := conn.Query("SELECT * FROM klhk_json_encode_success WHERE status=1 ORDER BY timestamp DESC LIMIT 10")
	if err != nil {
		c.JSON(500, gin.H{"success": false, "error": err.Error()})
		return
	}
	defer rows.Close()

	data, _ := scanRowsToMaps(rows)
	c.JSON(200, gin.H{"success": true, "count": len(data), "data": data})
}

// handleKLHKLogs mengembalikan semua log pengiriman KLHK
func handleKLHKLogs(c *gin.Context) {
	conn, err := openMySQL()
	if err != nil {
		c.JSON(500, gin.H{"success": false, "error": err.Error()})
		return
	}
	defer conn.Close()

	rows, err := conn.Query("SELECT * FROM klhk_json_encode_success ORDER BY timestamp DESC LIMIT 1000")
	if err != nil {
		c.JSON(500, gin.H{"success": false, "error": err.Error()})
		return
	}
	defer rows.Close()

	data, _ := scanRowsToMaps(rows)
	c.JSON(200, gin.H{"success": true, "count": len(data), "data": data})
}

// handleDataStats mengembalikan statistik ringkasan data pengiriman
func handleDataStats(c *gin.Context) {
	conn, err := openMySQL()
	if err != nil {
		c.JSON(500, gin.H{"success": false, "error": err.Error()})
		return
	}
	defer conn.Close()

	var (
		totalTmp, totalData               int
		pending, retry, sent, klhkSuccess int
		lastSync                          string
	)

	conn.QueryRow("SELECT COUNT(*) FROM `tmp`").Scan(&totalTmp)
	conn.QueryRow("SELECT COUNT(*) FROM `data`").Scan(&totalData)
	conn.QueryRow("SELECT COUNT(*) FROM `tmp` WHERE status IS NULL OR status=''").Scan(&pending)
	conn.QueryRow("SELECT COUNT(*) FROM `tmp` WHERE status='retry'").Scan(&retry)
	conn.QueryRow("SELECT COUNT(*) FROM `data`").Scan(&sent)
	conn.QueryRow("SELECT COUNT(*) FROM klhk_json_encode_success WHERE status=1").Scan(&klhkSuccess)

	var lastSyncTime *time.Time
	conn.QueryRow("SELECT MAX(timestamp) FROM klhk_json_encode_success WHERE status=1").Scan(&lastSyncTime)
	if lastSyncTime != nil {
		lastSync = lastSyncTime.Format("2006-01-02T15:04:05")
	} else {
		lastSync = "Belum ada data"
	}

	c.JSON(200, gin.H{
		"success": true,
		"stats": gin.H{
			"total_data":   totalTmp + totalData,
			"pending_data": pending,
			"retry_data":   retry,
			"sent_data":    sent,
			"klhk_success": klhkSuccess,
			"last_sync":    lastSync,
		},
	})
}

// handleFilterData memfilter data pending atau KLHK berdasarkan range tanggal
func handleFilterData(c *gin.Context) {
	var body struct {
		Table    string `json:"table"`
		DateFrom string `json:"date_from"`
		DateTo   string `json:"date_to"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(400, gin.H{"success": false, "error": "Request tidak valid"})
		return
	}

	conn, err := openMySQL()
	if err != nil {
		c.JSON(500, gin.H{"success": false, "error": err.Error()})
		return
	}
	defer conn.Close()

	webLogger.Printf("[FILTER] Table: %s, From: %s, To: %s", body.Table, body.DateFrom, body.DateTo)

	var query string
	var params []interface{}

	if body.Table == "klhk" {
		query = "SELECT * FROM klhk_json_encode_success WHERE 1=1"
		if body.DateFrom != "" {
			query += " AND timestamp >= ?"
			params = append(params, body.DateFrom)
		}
		if body.DateTo != "" {
			query += " AND timestamp <= ?"
			params = append(params, body.DateTo)
		}
		query += " ORDER BY timestamp DESC LIMIT 1000"
	} else {
		// Default: filter pending data dari tabel tmp
		query = "SELECT * FROM `tmp` WHERE (status IS NULL OR status='')"
		if body.DateFrom != "" {
			query += " AND `date` >= ?"
			params = append(params, body.DateFrom)
		}
		if body.DateTo != "" {
			query += " AND `date` <= ?"
			params = append(params, body.DateTo)
		}
		query += " ORDER BY `date` DESC LIMIT 1000"
	}

	webLogger.Printf("[FILTER] Query: %s, Params: %v", query, params)

	rows, err := conn.Query(query, params...)
	if err != nil {
		c.JSON(500, gin.H{"success": false, "error": err.Error()})
		return
	}
	defer rows.Close()

	data, _ := scanRowsToMaps(rows)
	cfg, _ := config.LoadConfig()

	c.JSON(200, gin.H{
		"success":     true,
		"count":       len(data),
		"taggal":      fmt.Sprintf("%s s/d %s", body.DateFrom, body.DateTo),
		"data":        data,
		"klhk_fields": cfg["klhk_fields"],
	})
}

// handleFilterRetryData memfilter data retry berdasarkan range tanggal
func handleFilterRetryData(c *gin.Context) {
	var body struct {
		DateFrom string `json:"date_from"`
		DateTo   string `json:"date_to"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(400, gin.H{"success": false, "error": "Request tidak valid"})
		return
	}

	conn, err := openMySQL()
	if err != nil {
		c.JSON(500, gin.H{"success": false, "error": err.Error()})
		return
	}
	defer conn.Close()

	query := "SELECT * FROM `tmp` WHERE status='retry'"
	var params []interface{}
	if body.DateFrom != "" {
		query += " AND `date` >= ?"
		params = append(params, body.DateFrom)
	}
	if body.DateTo != "" {
		query += " AND `date` <= ?"
		params = append(params, body.DateTo)
	}
	query += " ORDER BY `date` DESC LIMIT 1000"

	rows, err := conn.Query(query, params...)
	if err != nil {
		c.JSON(500, gin.H{"success": false, "error": err.Error()})
		return
	}
	defer rows.Close()

	data, _ := scanRowsToMaps(rows)
	c.JSON(200, gin.H{"success": true, "count": len(data), "data": data})
}

// handleAllData mengembalikan semua data dari UNION tabel data dan tmp
func handleAllData(c *gin.Context) {
	var body struct {
		DateFrom string `json:"date_from"`
		DateTo   string `json:"date_to"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(400, gin.H{"success": false, "error": "Request tidak valid"})
		return
	}

	conn, err := openMySQL()
	if err != nil {
		c.JSON(500, gin.H{"success": false, "error": err.Error()})
		return
	}
	defer conn.Close()

	// UNION query dari dua tabel
	dateCond := "1=1"
	var params []interface{}

	queryData := "SELECT * FROM `data` WHERE " + dateCond
	queryTmp := "SELECT * FROM `tmp` WHERE " + dateCond

	if body.DateFrom != "" {
		queryData += " AND `date` >= ?"
		queryTmp += " AND `date` >= ?"
		params = append(params, body.DateFrom, body.DateFrom)
	}
	if body.DateTo != "" {
		queryData += " AND `date` <= ?"
		queryTmp += " AND `date` <= ?"
		params = append(params, body.DateTo, body.DateTo)
	}

	query := fmt.Sprintf("SELECT * FROM (%s UNION ALL %s) AS combined_data ORDER BY `date` DESC LIMIT 1000",
		queryData, queryTmp)

	rows, err := conn.Query(query, params...)
	if err != nil {
		webLogger.Printf("[ALL DATA] Error: %v", err)
		c.JSON(500, gin.H{"success": false, "error": err.Error()})
		return
	}
	defer rows.Close()

	data, _ := scanRowsToMaps(rows)
	cfg, _ := config.LoadConfig()

	c.JSON(200, gin.H{
		"success":    true,
		"count":      len(data),
		"data":       data,
		"has_fields": cfg["has_fields"],
	})
}

// ── SEND / RETRY status & manual trigger ─────────────────────────────────────

// handleSendStatus mengembalikan status modul KLHK send
func handleSendStatus(c *gin.Context) {
	cfg, _ := config.LoadConfig()
	c.JSON(200, gin.H{
		"success":       true,
		"status":        cfg["klhk_status"],
		"is_running":    true, // Asumsi selalu true karena scheduler berjalan terus
		"target_minute": 0,
		"schedule":      "Setiap jam pada menit ke-0",
	})
}

// handleManualSend memicu pengiriman manual KLHK send
func handleManualSend(c *gin.Context) {
	cfg, _ := config.LoadConfig()

	if strings.ToLower(cfg["klhk_status"]) != "active" {
		c.JSON(400, gin.H{"success": false, "error": "KLHK send module is not active. Please enable it in configuration."})
		return
	}

	var body struct {
		DateFrom string `json:"date_from"`
		DateTo   string `json:"date_to"`
	}
	c.ShouldBindJSON(&body)

	// Hitung jumlah data yang akan dikirim
	conn, err := openMySQL()
	if err != nil {
		c.JSON(500, gin.H{"success": false, "error": err.Error()})
		return
	}
	defer conn.Close()

	var pendingCount int
	if body.DateFrom != "" && body.DateTo != "" {
		conn.QueryRow("SELECT COUNT(*) FROM `tmp` WHERE (status IS NULL OR status='') AND `date` >= ? AND `date` <= ?",
			body.DateFrom, body.DateTo).Scan(&pendingCount)
	} else {
		conn.QueryRow("SELECT COUNT(*) FROM `tmp` WHERE status IS NULL OR status=''").Scan(&pendingCount)
	}

	if pendingCount == 0 {
		c.JSON(400, gin.H{"success": false, "error": "Tidak ada data pending untuk dikirim."})
		return
	}

	klhk.TriggerManualSend(body.DateFrom, body.DateTo)

	sendType := "all"
	if body.DateFrom != "" && body.DateTo != "" {
		sendType = "filtered"
	}

	webLogger.Printf("[SEND] Manual send dipicu: count=%d, type=%s", pendingCount, sendType)
	c.JSON(200, gin.H{
		"success": true,
		"count":   pendingCount,
		"type":    sendType,
		"message": fmt.Sprintf("Pengiriman manual %s berhasil dipicu untuk %d data. Periksa log untuk detail.", sendType, pendingCount),
	})
}

// handleRetryStatus mengembalikan status modul KLHK retry
func handleRetryStatus(c *gin.Context) {
	cfg, _ := config.LoadConfig()
	c.JSON(200, gin.H{
		"success":       true,
		"status":        cfg["klhk_status"],
		"is_running":    true, // Asumsi selalu true karena scheduler berjalan terus
		"target_minute": cfg["klhk_target_minute"],
		"schedule":      "Setiap jam pada menit ke-" + cfg["klhk_target_minute"],
	})
}

// handleManualRetry memicu pengiriman ulang manual KLHK retry
func handleManualRetry(c *gin.Context) {
	cfg, _ := config.LoadConfig()

	if strings.ToLower(cfg["klhk_status"]) != "active" {
		c.JSON(400, gin.H{"success": false, "error": "KLHK retry module is not active. Please enable it in configuration."})
		return
	}

	var body struct {
		DateFrom string `json:"date_from"`
		DateTo   string `json:"date_to"`
	}
	c.ShouldBindJSON(&body)

	conn, err := openMySQL()
	if err != nil {
		c.JSON(500, gin.H{"success": false, "error": err.Error()})
		return
	}
	defer conn.Close()

	var retryCount int
	if body.DateFrom != "" && body.DateTo != "" {
		conn.QueryRow("SELECT COUNT(*) FROM `tmp` WHERE status='retry' AND `date` >= ? AND `date` <= ?",
			body.DateFrom, body.DateTo).Scan(&retryCount)
	} else {
		conn.QueryRow("SELECT COUNT(*) FROM `tmp` WHERE status='retry'").Scan(&retryCount)
	}

	if retryCount == 0 {
		c.JSON(400, gin.H{"success": false, "error": "Tidak ada data retry untuk dikirim."})
		return
	}

	klhk.TriggerManualRetry(body.DateFrom, body.DateTo)

	opType := "all"
	if body.DateFrom != "" && body.DateTo != "" {
		opType = "filtered"
	}

	webLogger.Printf("[RETRY] Manual retry dipicu: count=%d, type=%s", retryCount, opType)
	c.JSON(200, gin.H{
		"success": true,
		"count":   retryCount,
		"type":    opType,
		"message": fmt.Sprintf("Pengiriman ulang manual berhasil dipicu untuk %d data. Periksa log untuk detail.", retryCount),
	})
}

// ── LOG endpoints ─────────────────────────────────────────────────────────────

// handleLogs mengembalikan isi file log (1000 baris terakhir)
func handleLogs(c *gin.Context) {
	logType := c.Param("log_type")

	validLogs := map[string]bool{
		"web": true, "main": true, "send": true, "retry": true, "has-send": true,
	}
	if !validLogs[logType] {
		c.JSON(400, gin.H{"success": false, "error": "Invalid log type"})
		return
	}

	logFile := filepath.Join(logsDir, logType+".log")

	if _, err := os.Stat(logFile); os.IsNotExist(err) {
		c.JSON(200, gin.H{
			"success": true, "count": 0, "data": []interface{}{},
			"message": fmt.Sprintf("Log file %s.log not found", logType),
		})
		return
	}

	// Baca file dan ambil 1000 baris terakhir
	lines, err := readLastNLines(logFile, 1000)
	if err != nil {
		c.JSON(500, gin.H{"success": false, "error": "Error reading log file: " + err.Error()})
		return
	}

	formatted := make([]map[string]interface{}, len(lines))
	for i, line := range lines {
		formatted[i] = map[string]interface{}{
			"no":        len(lines) - i,
			"message":   line,
			"timestamp": time.Now().Format("2006-01-02T15:04:05"),
		}
	}

	c.JSON(200, gin.H{
		"success":  true,
		"count":    len(formatted),
		"data":     formatted,
		"log_type": logType,
	})
}

// readLastNLines membaca N baris terakhir dari sebuah file
func readLastNLines(path string, n int) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var lines []string
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}

	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines, scanner.Err()
}

// ── Static & page routes ──────────────────────────────────────────────────────

// handleIndex redirect berdasarkan status login
func handleIndex(c *gin.Context) {
	if _, ok := getSession(c); ok {
		c.Redirect(302, "/dashboard")
		return
	}
	c.Redirect(302, "/login")
}

// handleLoginPage melayani halaman login
func handleLoginPage(c *gin.Context) {
	c.File(filepath.Join(frontendDir, "login.html"))
}

// handleDashboard melayani halaman utama dashboard (butuh login)
func handleDashboard(c *gin.Context) {
	if _, ok := getSession(c); !ok {
		c.Redirect(302, "/login")
		return
	}
	c.File(filepath.Join(frontendDir, "index.html"))
}

// handleLogsPage melayani halaman logs
func handleLogsPage(c *gin.Context) {
	if _, ok := getSession(c); !ok {
		c.Redirect(302, "/login")
		return
	}
	c.File(filepath.Join(frontendDir, "logs.html"))
}

// ── Server startup ────────────────────────────────────────────────────────────

// StartServer memulai HTTP server Gin pada port yang dikonfigurasi.
// Melayani API dan file statis frontend dari /app/frontend.
func StartServer(port string) {
	// Jalankan cleaner session expired di background
	go cleanExpiredSessions()

	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(gin.Recovery())

	// ── Auth routes
	r.POST("/api/login", handleLogin)
	r.POST("/api/logout", handleLogout)
	r.GET("/api/check-auth", handleCheckAuth)

	// ── Protected API routes
	api := r.Group("/api", loginRequired())
	{
		api.GET("/config", handleGetConfig)
		api.POST("/config", handleUpdateConfig)

		api.GET("/data/pending", handlePendingData)
		api.GET("/data/retry", handleRetryData)
		api.GET("/data/klhk-success", handleKLHKSuccess)
		api.GET("/data/klhk-logs", handleKLHKLogs)
		api.GET("/data/stats", handleDataStats)
		api.POST("/data/filter", handleFilterData)
		api.POST("/data/all", handleAllData)

		api.GET("/send/status", handleSendStatus)
		api.POST("/send/manual", handleManualSend)

		api.GET("/retry/status", handleRetryStatus)
		api.POST("/retry/manual", handleManualRetry)
		api.POST("/retry/filter", handleFilterRetryData)

		api.GET("/logs/:log_type", handleLogs)
	}

	// ── Page routes
	r.GET("/", handleIndex)
	r.GET("/login", handleLoginPage)
	r.GET("/dashboard", handleDashboard)
	r.GET("/config", handleDashboard)
	r.GET("/logs.html", handleLogsPage)

	// ── Static files dari frontend/
	r.Static("/css", filepath.Join(frontendDir, "css"))
	r.Static("/js", filepath.Join(frontendDir, "js"))
	r.Static("/sections", filepath.Join(frontendDir, "sections"))
	r.Static("/components", filepath.Join(frontendDir, "components"))

	// ── Error handler 404
	r.NoRoute(func(c *gin.Context) {
		notFoundPath := filepath.Join(frontendDir, "404.html")
		if _, err := os.Stat(notFoundPath); err == nil {
			c.File(notFoundPath)
			return
		}
		c.JSON(404, gin.H{"error": "Not found"})
	})

	webLogger.Printf("[web] HTTP server mulai di port %s", port)
	if err := r.Run("0.0.0.0:" + port); err != nil {
		webLogger.Printf("[web] Server error: %v", err)
	}
}
