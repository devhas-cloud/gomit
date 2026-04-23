// Package has mengelola pengiriman data ke HAS Portal API.
// Berjalan setiap menit dan mengirim data yang belum dikirim (has=0).
package has

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"txmit/backend/config"
	"txmit/backend/db"
)

// hasLogger menulis ke /app/logs/has-send.log
var hasLogger *log.Logger

func init() {
	os.MkdirAll(config.AppDir+"/logs", 0755)
	f, err := os.OpenFile(config.AppDir+"/logs/has-send.log", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		hasLogger = log.New(os.Stdout, "", 0)
		return
	}
	hasLogger = log.New(io.MultiWriter(f, os.Stdout), "", 0)
}

func writeHasLog(tz *time.Location, msg string) {
	ts := time.Now().In(tz).Format("2006-01-02 15:04:05")
	hasLogger.Printf("[%s] %s", ts, msg)
}

// hasCfg menyimpan konfigurasi runtime HAS sender
type hasCfg struct {
	status      string
	apiEndpoint string
	tokenAPI    string
	deviceID    string
	fields      []string
	mysqlDSN    string
	tz          *time.Location
}

// loadHASConfig memuat konfigurasi HAS dari config.db
func loadHASConfig() (*hasCfg, error) {
	cfg, err := config.LoadConfig()
	if err != nil {
		return nil, err
	}

	tzName := cfg["timezone"]
	if tzName == "" {
		tzName = "Asia/Jakarta"
	}
	tz, err := time.LoadLocation(tzName)
	if err != nil {
		tz = time.UTC
	}

	// Parse FIELDS dari string yang dipisahkan koma
	fields := parseHASFields(cfg["has_fields"])
	if len(fields) == 0 {
		return nil, fmt.Errorf("has_fields tidak dikonfigurasi")
	}

	tokenAPI := cfg["has_token_api"]
	if tokenAPI == "" {
		return nil, fmt.Errorf("has_token_api tidak dikonfigurasi")
	}

	return &hasCfg{
		status:      cfg["has_status"],
		apiEndpoint: cfg["has_api_url"],
		tokenAPI:    tokenAPI,
		deviceID:    cfg["device_id"],
		fields:      fields,
		tz:          tz,
	}, nil
}

// parseHASFields memisahkan string fields dan membuang whitespace
func parseHASFields(s string) []string {
	parts := strings.Split(s, ",")
	result := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			result = append(result, p)
		}
	}
	return result
}

// ambilData mengambil data dari tabel 'data' yang belum dikirim ke HAS (has=0)
func ambilData(fields []string, dateStr string) ([][]interface{}, error) {
	conn, err := db.Open()
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	quotedFields := make([]string, len(fields))
	for i, f := range fields {
		quotedFields[i] = "`" + f + "`"
	}
	fieldStr := strings.Join(quotedFields, ", ")

	query := fmt.Sprintf(
		"SELECT %s FROM `data` WHERE has='0' AND DATE_FORMAT(FROM_UNIXTIME(`datetime`), '%%Y-%%m-%%d %%H:%%i') <= ?",
		fieldStr)

	rows, err := conn.Query(query, dateStr)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result [][]interface{}
	for rows.Next() {
		scanDest := make([]interface{}, len(fields))
		scanPtrs := make([]interface{}, len(fields))
		for i := range scanDest {
			scanPtrs[i] = &scanDest[i]
		}
		if err := rows.Scan(scanPtrs...); err != nil {
			continue
		}
		result = append(result, scanDest)
	}
	return result, nil
}

// ambilTmp mengambil data dari tabel 'tmp' yang belum dikirim ke HAS (has=0)
func ambilTmp(fields []string, dateStr string) ([][]interface{}, error) {
	conn, err := db.Open()
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	quotedFields := make([]string, len(fields))
	for i, f := range fields {
		quotedFields[i] = "`" + f + "`"
	}
	fieldStr := strings.Join(quotedFields, ", ")

	query := fmt.Sprintf(
		"SELECT %s FROM `tmp` WHERE has='0' AND DATE_FORMAT(FROM_UNIXTIME(`datetime`), '%%Y-%%m-%%d %%H:%%i') <= ?",
		fieldStr)

	rows, err := conn.Query(query, dateStr)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result [][]interface{}
	for rows.Next() {
		scanDest := make([]interface{}, len(fields))
		scanPtrs := make([]interface{}, len(fields))
		for i := range scanDest {
			scanPtrs[i] = &scanDest[i]
		}
		if err := rows.Scan(scanPtrs...); err != nil {
			continue
		}
		result = append(result, scanDest)
	}
	return result, nil
}

// hasDataRecord adalah format satu record data untuk HAS API
type hasDataRecord struct {
	RecordedAt    string      `json:"recorded_at"`
	Timestamp     interface{} `json:"timestamp"`
	ParameterName string      `json:"parameter_name"`
	Value         interface{} `json:"value"`
}

// prosesData mengkonversi baris hasil query ke format yang diminta HAS API.
// Setiap baris menghasilkan N record (satu per parameter, tidak termasuk datetime).
func prosesData(rows [][]interface{}, fields []string, tz *time.Location) []hasDataRecord {
	var dataList []hasDataRecord

	for _, row := range rows {
		var recordedAt string
		var timestamp interface{}

		// Pass 1: ambil datetime dan hitung recorded_at
		for idx, field := range fields {
			if field == "datetime" {
				timestamp = row[idx]
				if ts, ok := toInt64(row[idx]); ok {
					t := time.Unix(ts, 0).In(tz)
					recordedAt = t.Format(time.RFC3339)
				}
				break
			}
		}

		// Pass 2: buat record untuk setiap parameter (bukan datetime)
		for idx, field := range fields {
			if field == "datetime" {
				continue
			}
			dataList = append(dataList, hasDataRecord{
				RecordedAt:    recordedAt,
				Timestamp:     timestamp,
				ParameterName: field,
				Value:         row[idx],
			})
		}
	}
	return dataList
}

// toInt64 mengkonversi interface{} ke int64 jika memungkinkan
func toInt64(v interface{}) (int64, bool) {
	switch val := v.(type) {
	case int64:
		return val, true
	case int32:
		return int64(val), true
	case float64:
		return int64(val), true
	case []byte:
		var n int64
		fmt.Sscan(string(val), &n)
		return n, true
	}
	return 0, false
}

// kirimKeHAS mengambil data dan mengirimkannya ke HAS API.
// Menggunakan X-API-Key header (bukan JWT seperti KLHK).
func kirimKeHAS(c *hasCfg, date time.Time) bool {
	dateStr := date.Format("2006-01-02 15:04")

	headers := map[string]string{
		"X-API-Key":    c.tokenAPI,
		"Content-Type": "application/json",
	}

	// Ambil data dari kedua tabel
	dataRows, err := ambilData(c.fields, dateStr)
	if err != nil {
		writeHasLog(c.tz, "Error ambil data: "+err.Error())
	}

	tmpRows, err := ambilTmp(c.fields, dateStr)
	if err != nil {
		writeHasLog(c.tz, "Error ambil tmp: "+err.Error())
	}

	// Gabungkan dan format data
	allData := prosesData(dataRows, c.fields, c.tz)
	allData = append(allData, prosesData(tmpRows, c.fields, c.tz)...)

	if len(allData) == 0 {
		writeHasLog(c.tz, fmt.Sprintf("Tidak ada data baru untuk dikirim ke HAS API pada %s.", dateStr))
		return false
	}

	// Bangun payload
	payload := map[string]interface{}{
		"device_id": c.deviceID,
		"data":      allData,
	}

	payloadBytes, _ := json.MarshalIndent(payload, "", "    ")
	writeHasLog(c.tz, "Payload:\n"+string(payloadBytes))

	// POST ke HAS API
	req, _ := http.NewRequest("POST", c.apiEndpoint, strings.NewReader(string(payloadBytes)))
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	client := &http.Client{Timeout: 35 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		writeHasLog(c.tz, "Error kirim ke HAS API: "+err.Error())
		return false
	}
	defer resp.Body.Close()

	if resp.StatusCode == 200 || resp.StatusCode == 201 {
		writeHasLog(c.tz, fmt.Sprintf("Data untuk %s berhasil dikirim ke HAS API.", dateStr))

		// Update status 'has' = 1 di kedua tabel
		conn, err := db.Open()
		if err != nil {
			writeHasLog(c.tz, "Gagal koneksi untuk update has: "+err.Error())
			return true
		}
		defer conn.Close()

		res1, _ := conn.Exec(
			"UPDATE `data` SET has='1' WHERE DATE_FORMAT(FROM_UNIXTIME(`datetime`), '%Y-%m-%d %H:%i') <= ?", dateStr)
		res2, _ := conn.Exec(
			"UPDATE `tmp` SET has='1' WHERE DATE_FORMAT(FROM_UNIXTIME(`datetime`), '%Y-%m-%d %H:%i') <= ?", dateStr)

		n1, _ := res1.RowsAffected()
		n2, _ := res2.RowsAffected()
		writeHasLog(c.tz, fmt.Sprintf("Status 'has' diperbarui: %d rows di 'data', %d rows di 'tmp'", n1, n2))
		return true
	}

	respBody, _ := io.ReadAll(resp.Body)
	writeHasLog(c.tz, fmt.Sprintf("Gagal kirim data. Status: %d, Response: %s", resp.StatusCode, string(respBody)))
	return false
}

// StartScheduler menjalankan scheduler HAS sender setiap menit tepat di detik ke-0.
// Dipanggil sebagai goroutine dari main.go.
func StartScheduler() {
	c, err := loadHASConfig()
	if err != nil {
		writeHasLog(time.UTC, "Konfigurasi HAS tidak lengkap: "+err.Error())
		// Tetap jalan, config akan di-reload setiap menit
		tz, _ := time.LoadLocation("Asia/Jakarta")
		c = &hasCfg{tz: tz}
	}

	writeHasLog(c.tz, "Service HAS aktif. Menunggu jadwal pengiriman data ke HAS API...")

	for {
		now := time.Now().In(c.tz)
		nextMinute := now.Truncate(time.Minute).Add(time.Minute)
		time.Sleep(time.Until(nextMinute))

		// Reload config agar perubahan segera berlaku
		newCfg, err := loadHASConfig()
		if err != nil {
			writeHasLog(c.tz, "Gagal reload config HAS: "+err.Error())
			continue
		}
		c = newCfg

		date := time.Now().In(c.tz).Truncate(time.Minute)

		if strings.ToLower(c.status) == "active" {
			kirimKeHAS(c, date)
		} else {
			writeHasLog(c.tz, "Service HAS tidak aktif. Lewati pengiriman data.")
		}
	}
}
