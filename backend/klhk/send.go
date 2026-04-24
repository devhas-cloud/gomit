// Package klhk mengelola pengiriman data ke API KLHK (Kementerian Lingkungan Hidup dan Kehutanan).
// File ini (send.go) menangani pengiriman data PENDING (status=NULL) setiap jam pada menit ke-0.
package klhk

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"gomit/backend/config"
	"gomit/backend/db"

	gojwt "github.com/golang-jwt/jwt/v5"
)

// ── Status tracking ──────────────────────────────────────────────────────────

// sendRunning menandai apakah proses send sedang berjalan (0=tidak, 1=ya)
var sendRunning int32

// IsSendRunning mengembalikan true jika proses KLHK send sedang berjalan
func IsSendRunning() bool { return atomic.LoadInt32(&sendRunning) == 1 }

// ── Logger ───────────────────────────────────────────────────────────────────

// sendLogger menulis ke /app/logs/send.log
var sendLogger *log.Logger

func init() {
	os.MkdirAll(config.AppDir+"/logs", 0755)
	f, err := os.OpenFile(config.AppDir+"/logs/send.log", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		sendLogger = log.New(os.Stdout, "", 0)
		return
	}
	sendLogger = log.New(io.MultiWriter(f, os.Stdout), "", 0)
}

func writeSendLog(tz *time.Location, msg string) {
	ts := time.Now().In(tz).Format("2006-01-02 15:04:05")
	sendLogger.Printf("[%s] %s", ts, msg)
}

// ── Shared types & helpers ────────────────────────────────────────────────────

// rowData mewakili satu baris hasil query MySQL (date + field values)
type rowData struct {
	dateVal time.Time
	vals    []interface{} // index 0 = date, 1.. = field values sesuai urutan fields
}

// parseFields memisahkan konfigurasi fields yang dipisahkan koma
func parseFields(s string) []string {
	parts := strings.Split(s, ",")
	result := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			result = append(result, p)
		}
	}
	return result
}

// loadTZ memuat time.Location dari nama timezone konfigurasi
func loadTZ(cfg map[string]string) *time.Location {
	tzName := cfg["timezone"]
	if tzName == "" {
		tzName = "Asia/Jakarta"
	}
	if tz, err := time.LoadLocation(tzName); err == nil {
		return tz
	}
	return time.UTC
}

// parseTargetMinutes mengurai string "5,10,15" menjadi slice integer
func parseTargetMinutes(s string) []int {
	parts := strings.Split(s, ",")
	result := make([]int, 0, len(parts))
	for _, p := range parts {
		if n, err := strconv.Atoi(strings.TrimSpace(p)); err == nil {
			result = append(result, n)
		}
	}
	return result
}

// getJWTToken mengambil secret key JWT dari endpoint token KLHK
func getJWTToken(tokenURL string, tz *time.Location, logger func(*time.Location, string)) (string, error) {
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Get(tokenURL)
	if err != nil {
		return "", fmt.Errorf("error koneksi token API: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("gagal dapat token, status: %d", resp.StatusCode)
	}
	token := strings.TrimSpace(string(body))
	if token == "" {
		return "", fmt.Errorf("token kosong dari server")
	}
	// Tidak log nilai token untuk keamanan (credential exposure)
	logger(tz, "Token JWT berhasil didapatkan")
	return token, nil
}

// buildKLHKPayload membangun slice payload dari rowData untuk dikirim ke KLHK.
// Field "flow" diubah namanya menjadi "debit" sesuai format API KLHK.
func buildKLHKPayload(fields []string, rows []rowData) []map[string]interface{} {
	payload := make([]map[string]interface{}, 0, len(rows))
	for _, r := range rows {
		item := make(map[string]interface{}, len(fields))
		for i, field := range fields {
			key := field
			if field == "flow" {
				key = "debit" // KLHK memakai nama "debit" untuk flow
			}
			val := r.vals[i+1] // vals[0] = date, vals[1..] = fields
			if val == nil {
				item[key] = 0
			} else {
				item[key] = val
			}
		}
		payload = append(payload, item)
	}
	return payload
}

// groupTimeRange mengambil waktu mulai dan akhir dari grup rowData
func groupTimeRange(group []rowData) (start, end string) {
	minT, maxT := group[0].dateVal, group[0].dateVal
	for _, r := range group {
		if r.dateVal.Before(minT) {
			minT = r.dateVal
		}
		if r.dateVal.After(maxT) {
			maxT = r.dateVal
		}
	}
	return minT.Format("2006-01-02 15:04:05"), maxT.Format("2006-01-02 15:04:05")
}

// queryAndGroupRows mengambil data dari tabel tmp dan mengelompokkan per jam.
// whereClause adalah kondisi WHERE setelah kata kunci WHERE.
func queryAndGroupRows(fields []string, whereClause string, params []interface{}) ([]string, map[string][]rowData, error) {
	conn, err := db.Open()
	if err != nil {
		return nil, nil, err
	}
	defer conn.Close()

	quotedFields := make([]string, len(fields))
	for i, f := range fields {
		quotedFields[i] = "`" + f + "`"
	}
	selectFields := strings.Join(append([]string{"`date`"}, quotedFields...), ", ")
	query := fmt.Sprintf("SELECT %s FROM `tmp` WHERE %s ORDER BY id ASC", selectFields, whereClause)

	rows, err := conn.Query(query, params...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	grouped := make(map[string][]rowData)
	var orderedKeys []string
	seenKeys := make(map[string]bool)

	for rows.Next() {
		scanDest := make([]interface{}, len(fields)+1)
		scanPtrs := make([]interface{}, len(fields)+1)
		for i := range scanDest {
			scanPtrs[i] = &scanDest[i]
		}
		if err := rows.Scan(scanPtrs...); err != nil {
			continue
		}
		dateVal, ok := scanDest[0].(time.Time)
		if !ok {
			continue
		}
		key := fmt.Sprintf("%s %02d:00", dateVal.Format("2006-01-02"), dateVal.Hour())
		if !seenKeys[key] {
			orderedKeys = append(orderedKeys, key)
			seenKeys[key] = true
		}
		grouped[key] = append(grouped[key], rowData{dateVal: dateVal, vals: scanDest})
	}

	return orderedKeys, grouped, nil
}

// kirimKeLHK mengirim satu batch data ke KLHK API menggunakan JWT.
// category: "send" atau "retry" (untuk pencatatan log).
func kirimKeLHK(tz *time.Location, uid, apiEndpoint, tokenURL string,
	payload []map[string]interface{}, start, end, category string,
	logger func(*time.Location, string)) {

	conn, err := db.Open()
	if err != nil {
		logger(tz, "Gagal koneksi DB: "+err.Error())
		return
	}
	defer conn.Close()

	now := time.Now().In(tz)
	logger(tz, fmt.Sprintf("Mengirim data jam %s - %s", start, end))

	// 1. Ambil JWT token dari KLHK token endpoint
	keyToken, err := getJWTToken(tokenURL, tz, logger)
	if err != nil {
		logger(tz, "Gagal dapat token JWT: "+err.Error())
		conn.Exec("UPDATE `tmp` SET status='retry', keterangan='Gagal dapat token JWT' WHERE `date` >= ? AND `date` <= ?", start, end)
		db.InsertKLHKSuccess(now, "", "Gagal dapat token JWT", start+" - "+end, len(payload), false, category)
		return
	}

	// 2. Encode payload sebagai JWT HS256 dengan secret dari token endpoint
	claims := gojwt.MapClaims{"uid": uid, "data": payload}
	jwtToken := gojwt.NewWithClaims(gojwt.SigningMethodHS256, claims)
	encoded, err := jwtToken.SignedString([]byte(keyToken))
	if err != nil {
		logger(tz, "Gagal encode JWT: "+err.Error())
		return
	}
	// Tidak log encoded JWT (berisi data kredensial)
	logger(tz, fmt.Sprintf("Payload JWT dikodekan, panjang=%d karakter", len(encoded)))

	// 3. POST ke KLHK API dengan body {"token": <encoded_jwt>}
	reqBody, _ := json.Marshal(map[string]string{"token": encoded})
	httpReq, _ := http.NewRequest("POST", apiEndpoint, strings.NewReader(string(reqBody)))
	httpReq.Header.Set("Authorization", "Bearer "+keyToken)
	httpReq.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 75 * time.Second}
	resp, err := client.Do(httpReq)
	if err != nil {
		logger(tz, "Error kirim data: "+err.Error())
		conn.Exec("UPDATE `tmp` SET status='retry', keterangan=? WHERE `date` >= ? AND `date` <= ?", err.Error(), start, end)
		db.InsertKLHKSuccess(now, encoded, err.Error(), start+" - "+end, len(payload), false, category)
		return
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	respStr := string(respBody)
	logger(tz, "API Response: "+respStr)

	// 4. Parse respons dan update status di database
	var result map[string]interface{}
	json.Unmarshal(respBody, &result)

	success := isSuccessResponse(result)

	if success {
		// Berhasil: update status, salin ke tabel data, hapus dari tmp
		conn.Exec("UPDATE `tmp` SET dateterkirim=?, status='terkirim', keterangan='sukses' WHERE `date` >= ? AND `date` <= ?", now, start, end)
		conn.Exec("INSERT INTO `data` SELECT * FROM `tmp` WHERE `date` >= ? AND `date` <= ?", start, end)
		conn.Exec("DELETE FROM `tmp` WHERE `date` >= ? AND `date` <= ?", start, end)
		db.InsertKLHKSuccess(now, encoded, respStr, start+" - "+end, len(payload), true, category)
		logger(tz, "Data berhasil dikirim & diproses.")
	} else {
		db.InsertKLHKSuccess(now, encoded, respStr, start+" - "+end, len(payload), false, category)
		desc := ""
		if d, ok := result["desc"]; ok {
			desc = fmt.Sprintf("%v", d)
		}
		logger(tz, "Gagal kirim: "+desc)

		if strings.Contains(strings.ToLower(desc), "duplikasi") {
			// Data duplikat: tetap pindahkan agar tidak tersangkut terus
			conn.Exec("UPDATE `tmp` SET dateterkirim=?, status='terkirim', keterangan='Terkirim duplikasi data, Check Manual' WHERE `date` >= ? AND `date` <= ?", now, start, end)
			conn.Exec("INSERT INTO `data` SELECT * FROM `tmp` WHERE `date` >= ? AND `date` <= ?", start, end)
			conn.Exec("DELETE FROM `tmp` WHERE `date` >= ? AND `date` <= ?", start, end)
		} else {
			conn.Exec("UPDATE `tmp` SET status='retry', keterangan=? WHERE `date` >= ? AND `date` <= ?", desc, start, end)
		}
	}
}

// isSuccessResponse memeriksa apakah respons API KLHK bernilai sukses
func isSuccessResponse(result map[string]interface{}) bool {
	sv, ok := result["status"]
	if !ok || sv == nil {
		return false
	}
	switch v := sv.(type) {
	case bool:
		return v
	case float64:
		return v != 0
	case string:
		return v == "true" || v == "1"
	}
	return false
}

// ── KLHK Send ─────────────────────────────────────────────────────────────────

// sendAmbilData mengambil data PENDING (status=NULL) dari tmp dan mengirim ke KLHK per jam.
// dateFrom/dateTo opsional untuk filter range tanggal (digunakan oleh manual trigger).
func sendAmbilData(tz *time.Location, cfg map[string]string, dateFrom, dateTo string) {
	now := time.Now().In(tz).Truncate(time.Minute).Format("2006-01-02 15:04:05")

	fields := parseFields(cfg["klhk_fields"])
	uid := cfg["klhk_uid"]
	apiEndpoint := cfg["klhk_api_url"]
	tokenURL := cfg["klhk_token_url"]

	writeSendLog(tz, fmt.Sprintf("Fungsi ambil_data() dipanggil - STATUS: %s", cfg["klhk_status"]))
	if dateFrom != "" || dateTo != "" {
		writeSendLog(tz, fmt.Sprintf("Filter date_from: %s, date_to: %s", dateFrom, dateTo))
	}

	var whereClause string
	var params []interface{}

	if dateFrom != "" && dateTo != "" {
		whereClause = "status IS NULL AND `date` >= ? AND `date` <= ?"
		params = []interface{}{dateFrom, dateTo}
	} else {
		whereClause = "status IS NULL AND `date` < ?"
		params = []interface{}{now}
	}

	writeSendLog(tz, "Menghubungkan ke database...")
	orderedKeys, grouped, err := queryAndGroupRows(fields, whereClause, params)
	if err != nil {
		writeSendLog(tz, "DB Error: "+err.Error())
		return
	}

	total := 0
	for _, g := range grouped {
		total += len(g)
	}
	writeSendLog(tz, fmt.Sprintf("Ditemukan %d baris data pending", total))
	if len(orderedKeys) == 0 {
		writeSendLog(tz, "Tidak ada data pending untuk dikirim.")
		return
	}

	for _, key := range orderedKeys {
		group := grouped[key]
		start, end := groupTimeRange(group)
		payload := buildKLHKPayload(fields, group)
		writeSendLog(tz, fmt.Sprintf("Mengumpulkan data jam %s - %s dengan %d entri", start, end, len(payload)))
		kirimKeLHK(tz, uid, apiEndpoint, tokenURL, payload, start, end, "send", writeSendLog)
	}
}

// TriggerManualSend memicu pengiriman manual KLHK send di goroutine terpisah.
// dateFrom dan dateTo opsional untuk filter range tanggal.
func TriggerManualSend(dateFrom, dateTo string) {
	go func() {
		atomic.StoreInt32(&sendRunning, 1)
		defer atomic.StoreInt32(&sendRunning, 0)
		cfg, _ := config.LoadConfig()
		tz := loadTZ(cfg)
		writeSendLog(tz, "Manual send dipicu")
		sendAmbilData(tz, cfg, dateFrom, dateTo)
	}()
}

// StartSendScheduler menjalankan scheduler KLHK send setiap jam pada menit ke-0.
// Dipanggil sebagai goroutine dari main.go.
func StartSendScheduler() {
	cfg, _ := config.LoadConfig()
	tz := loadTZ(cfg)
	writeSendLog(tz, "Service KLHK Send aktif. Menunggu eksekusi setiap jam pada menit ke-0")

	var lastRun time.Time

	for {
		now := time.Now().In(tz)
		nextMinute := now.Truncate(time.Minute).Add(time.Minute)
		time.Sleep(time.Until(nextMinute))

		now = time.Now().In(tz)
		if now.Minute() != 0 {
			continue
		}

		runTime := now.Truncate(time.Minute)
		if runTime.Equal(lastRun) {
			continue
		}
		lastRun = runTime

		cfg, err := config.LoadConfig()
		if err != nil {
			writeSendLog(tz, "Gagal reload config: "+err.Error())
			continue
		}
		tz = loadTZ(cfg)

		if strings.ToLower(cfg["klhk_status"]) != "active" {
			writeSendLog(tz, "Module KLHK Send tidak aktif. Melewati eksekusi.")
			continue
		}

		writeSendLog(tz, fmt.Sprintf("Menjalankan scheduler pada %s", now.Format("2006-01-02 15:04:05")))
		atomic.StoreInt32(&sendRunning, 1)
		sendAmbilData(tz, cfg, "", "")
		atomic.StoreInt32(&sendRunning, 0)
	}
}
