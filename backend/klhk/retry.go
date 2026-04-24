// File retry.go menangani pengiriman ulang data RETRY (status='retry') pada menit target.
// Scheduler berjalan setiap menit dan eksekusi saat menit masuk ke daftar klhk_target_minute.
package klhk

import (
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"gomit/backend/config"
)

// ── Status tracking ──────────────────────────────────────────────────────────

// retryRunning menandai apakah proses retry sedang berjalan (0=tidak, 1=ya)
var retryRunning int32

// IsRetryRunning mengembalikan true jika proses KLHK retry sedang berjalan
func IsRetryRunning() bool { return atomic.LoadInt32(&retryRunning) == 1 }

// ── Logger ───────────────────────────────────────────────────────────────────

// retryLogger menulis ke /app/logs/retry.log
var retryLogger *log.Logger

func initRetryLogger() {
	os.MkdirAll(config.AppDir+"/logs", 0755)
	f, err := os.OpenFile(config.AppDir+"/logs/retry.log", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		retryLogger = log.New(os.Stdout, "", 0)
		return
	}
	retryLogger = log.New(io.MultiWriter(f, os.Stdout), "", 0)
}

func writeRetryLog(tz *time.Location, msg string) {
	if retryLogger == nil {
		initRetryLogger()
	}
	ts := time.Now().In(tz).Format("2006-01-02 15:04:05")
	retryLogger.Printf("[%s] %s", ts, msg)
}

// ── KLHK Retry ───────────────────────────────────────────────────────────────

// retryAmbilData mengambil data RETRY (status='retry') dari tmp dan mengirim ulang ke KLHK per jam.
// dateFrom/dateTo opsional untuk filter range tanggal (digunakan oleh manual trigger).
func retryAmbilData(tz *time.Location, cfg map[string]string, dateFrom, dateTo string) {
	now := time.Now().In(tz).Truncate(time.Minute).Format("2006-01-02 15:04:05")

	fields := parseFields(cfg["klhk_fields"])
	uid := cfg["klhk_uid"]
	apiEndpoint := cfg["klhk_api_url"]
	tokenURL := cfg["klhk_token_url"]

	writeRetryLog(tz, fmt.Sprintf("Fungsi ambil_data() dipanggil - STATUS: %s", cfg["klhk_status"]))

	if dateFrom != "" && dateTo != "" {
		writeRetryLog(tz, fmt.Sprintf("Mode Filter Tanggal: dari %s hingga %s", dateFrom, dateTo))
	} else {
		writeRetryLog(tz, "Mode Pengiriman: mengirim semua data retry")
	}

	var whereClause string
	var params []interface{}

	if dateFrom != "" && dateTo != "" {
		whereClause = "status='retry' AND `date` >= ? AND `date` <= ?"
		params = []interface{}{dateFrom, dateTo}
	} else {
		whereClause = "status='retry' AND `date` < ?"
		params = []interface{}{now}
	}

	writeRetryLog(tz, "Menghubungkan ke database...")
	orderedKeys, grouped, err := queryAndGroupRows(fields, whereClause, params)
	if err != nil {
		writeRetryLog(tz, "DB Error: "+err.Error())
		return
	}

	total := 0
	for _, g := range grouped {
		total += len(g)
	}
	writeRetryLog(tz, fmt.Sprintf("Ditemukan %d baris data retry", total))
	if len(orderedKeys) == 0 {
		writeRetryLog(tz, "Tidak ada data retry untuk dikirim.")
		return
	}

	for _, key := range orderedKeys {
		group := grouped[key]
		start, end := groupTimeRange(group)
		payload := buildKLHKPayload(fields, group)
		writeRetryLog(tz, fmt.Sprintf("Mengumpulkan data Retry jam %s - %s dengan %d entri", start, end, len(payload)))
		kirimKeLHK(tz, uid, apiEndpoint, tokenURL, payload, start, end, "retry", writeRetryLog)
	}
}

// TriggerManualRetry memicu pengiriman ulang manual KLHK di goroutine terpisah.
// dateFrom dan dateTo opsional untuk filter range tanggal.
func TriggerManualRetry(dateFrom, dateTo string) {
	go func() {
		atomic.StoreInt32(&retryRunning, 1)
		defer atomic.StoreInt32(&retryRunning, 0)
		cfg, _ := config.LoadConfig()
		tz := loadTZ(cfg)
		writeRetryLog(tz, "Manual retry dipicu")
		retryAmbilData(tz, cfg, dateFrom, dateTo)
	}()
}

// StartRetryScheduler menjalankan scheduler KLHK retry pada menit-menit target (klhk_target_minute).
// Dipanggil sebagai goroutine dari main.go.
func StartRetryScheduler() {
	initRetryLogger()

	cfg, _ := config.LoadConfig()
	tz := loadTZ(cfg)
	writeRetryLog(tz, "Service KLHK Retry aktif. Menunggu eksekusi scheduler.")

	var lastRun time.Time
	var lastReloadMinute int = -1

	for {
		now := time.Now().In(tz)
		nextMinute := now.Truncate(time.Minute).Add(time.Minute)
		time.Sleep(time.Until(nextMinute))

		now = time.Now().In(tz)

		// Reload config setiap menit
		if now.Minute() != lastReloadMinute {
			if c, err := config.LoadConfig(); err == nil {
				cfg = c
				tz = loadTZ(cfg)
			}
			lastReloadMinute = now.Minute()
		}

		// Cek apakah menit sekarang termasuk dalam target minutes
		targetMinutes := parseTargetMinutes(cfg["klhk_target_minute"])
		istarget := false
		for _, m := range targetMinutes {
			if now.Minute() == m {
				istarget = true
				break
			}
		}
		if !istarget {
			continue
		}

		runTime := now.Truncate(time.Minute)
		if runTime.Equal(lastRun) {
			continue
		}
		lastRun = runTime

		if IsRetryRunning() {
			writeRetryLog(tz, "Proses sebelumnya masih berjalan. Skip eksekusi.")
			continue
		}

		if strings.ToLower(cfg["klhk_status"]) != "active" {
			writeRetryLog(tz, "Module KLHK Retry tidak aktif. Skip.")
			continue
		}

		writeRetryLog(tz, fmt.Sprintf("Menjalankan scheduler pada %s", now.Format("2006-01-02 15:04:05")))
		atomic.StoreInt32(&retryRunning, 1)
		retryAmbilData(tz, cfg, "", "")
		atomic.StoreInt32(&retryRunning, 0)
	}
}
