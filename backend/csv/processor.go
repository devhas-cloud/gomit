// Package csv memproses file CSV dari folder /app/csv dan menyimpan data ke MySQL.
// Berjalan sebagai scheduler yang aktif setiap menit tepat di detik ke-0.
package csv

import (
	"encoding/csv"
	"errors"
	"io"
	"log"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gomit/backend/config"
	"gomit/backend/db"
)

// csvFolder adalah direktori tempat file CSV masuk
var csvFolder = config.AppDir + "/csv"

// columnMap memetakan nama header CSV (lowercase) ke nama kolom backend.
// Kiri: bagian dari header CSV; Kanan: nama parameter backend
var columnMap = map[string]string{
	"measurement interval": "Interval_Timestamp",

	"ph - measured":  "ph",
	"orp - measured": "orp",
	"tds - measured": "tds",

	"conduct - measured":      "conduct",
	"conductivity - measured": "conduct",

	"do - measured":               "do",
	"dissolved oxygen - measured": "do",

	"salinity - measured": "salinity",

	"nh3n - measured":     "nh3n",
	"ammonium - measured": "nh3n",
	"amonia - measured":   "nh3n",

	"battery - measured": "battery",

	"depth - measured":     "depth",
	"kedalaman - measured": "depth",

	"debit - measured": "flow",
	"flow - measured":  "flow",
	"total flow":       "tflow",

	"turbidity - measured": "turb",
	"turbidit - measured":  "turb",

	"tss - measured":   "tss",
	"tsseq - measured": "tss",

	"cod - measured":   "cod",
	"codeq - measured": "cod",

	"bod - measured":   "bod",
	"bodeq - measured": "bod",

	"no3 - measured":    "no3",
	"no3eq - measured":  "no3",
	"nitrat - measured": "no3",

	"temperature - measured": "wtemp",
	"temperat - measured":    "wtemp",
	"temperature":            "wtemp",
	"suhu - measured":        "wtemp",

	"wpress - measured": "wpress",
}

// logger untuk CSV processor, menulis ke /app/logs/main.log
var logger *log.Logger

func init() {
	os.MkdirAll(config.AppDir+"/logs", 0755)
	f, err := os.OpenFile(config.AppDir+"/logs/main.log", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		logger = log.New(os.Stdout, "", 0)
		return
	}
	logger = log.New(io.MultiWriter(f, os.Stdout), "", 0)
}

// writeLog menulis log dengan timestamp timezone yang dikonfigurasi
func writeLog(tz *time.Location, msg string) {
	ts := time.Now().In(tz).Format("2006-01-02 15:04:05")
	logger.Printf("[%s] %s", ts, msg)
}

// toFloat mengkonversi string ke *float64, mengembalikan nil jika tidak valid
func toFloat(s string) *float64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) {
		return nil
	}
	return &v
}

// normalizeHeader mengubah header ke lowercase dan trim spasi
func normalizeHeader(h string) string {
	return strings.ToLower(strings.TrimSpace(h))
}

// prosesCsv memproses semua file CSV dan .csv.processing di csvFolder.
// File baru (.csv) di-rename ke .processing (lock), diproses, lalu dihapus jika sukses.
func prosesCsv(tz *time.Location, deviceID string) {
	files, err := os.ReadDir(csvFolder)
	if err != nil {
		writeLog(tz, "Gagal membuka folder CSV: "+err.Error())
		return
	}

	// Ambil file .csv dan .csv.processing
	var targets []string
	for _, f := range files {
		name := f.Name()
		lower := strings.ToLower(name)
		if strings.HasSuffix(lower, ".csv") || strings.HasSuffix(lower, ".csv.processing") {
			targets = append(targets, name)
		}
	}

	if len(targets) == 0 {
		writeLog(tz, "Tidak ada file CSV.")
		return
	}

	for _, filename := range targets {
		originalPath := filepath.Join(csvFolder, filename)
		var processingPath, displayName string

		if strings.HasSuffix(strings.ToLower(filename), ".csv") {
			// File baru: rename ke .processing sebagai lock mekanisme
			processingPath = originalPath + ".processing"
			if err := os.Rename(originalPath, processingPath); err != nil {
				writeLog(tz, filename+" sedang digunakan / belum selesai ditulis → dilewati")
				continue
			}
			displayName = filename
		} else {
			// File retry (.csv.processing): langsung proses
			processingPath = originalPath
			displayName = strings.TrimSuffix(filename, ".processing")
			writeLog(tz, "Retry file: "+displayName)
		}

		writeLog(tz, "\nMemproses file: "+displayName)
		processedOK := prosesFile(tz, processingPath, displayName, deviceID)

		// Hapus file setelah diproses (berhasil atau tidak)
		if processedOK {
			if err := os.Remove(processingPath); err != nil {
				writeLog(tz, "Gagal menghapus "+displayName+": "+err.Error())
			} else {
				writeLog(tz, "File "+displayName+" selesai diproses & dihapus.")
			}
		} else {
			os.Remove(processingPath)
		}
	}
}

// prosesFile membaca satu file CSV dan memasukkan setiap baris ke database.
// Mengembalikan true jika semua baris berhasil diproses.
func prosesFile(tz *time.Location, path, displayName, deviceID string) bool {
	f, err := os.Open(path)
	if err != nil {
		writeLog(tz, "Gagal membuka "+displayName+": "+err.Error())
		return false
	}
	defer f.Close()

	reader := csv.NewReader(f)
	reader.Comma = ';'
	reader.LazyQuotes = true

	// Skip baris pertama (baris kosong / deskripsi perangkat)
	if _, err := reader.Read(); err != nil {
		writeLog(tz, "File kosong atau gagal baca baris pertama.")
		return false
	}

	// Baca header
	originalHeaders, err := reader.Read()
	if err != nil {
		writeLog(tz, "Gagal baca header: "+err.Error())
		return false
	}
	writeLog(tz, "Header asli: "+strings.Join(originalHeaders, " | "))

	// Bangun peta index header → nama parameter backend
	headerIndex := make(map[string]int) // namabackend → index kolom
	for idx, h := range originalHeaders {
		normalized := normalizeHeader(h)
		for key, target := range columnMap {
			if strings.Contains(normalized, key) {
				headerIndex[target] = idx
			}
		}
	}
	writeLog(tz, "Header terdeteksi: "+headerIndexStr(headerIndex))

	processedOK := true

	// Proses setiap baris data
	for rowNum := 0; ; rowNum++ {
		row, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			writeLog(tz, "Error baca row "+strconv.Itoa(rowNum)+": "+err.Error())
			processedOK = false
			continue
		}

		// Helper ambil nilai string dari kolom berdasarkan nama backend
		getValue := func(key string) string {
			idx, ok := headerIndex[key]
			if !ok || idx >= len(row) {
				return ""
			}
			return strings.TrimSpace(row[idx])
		}

		// Parse timestamp
		var intervalTS time.Time
		var unixDT int64
		tsVal := getValue("Interval_Timestamp")
		if tsVal != "" {
			parsed, err := time.ParseInLocation("2006-01-02 15:04:05", tsVal, tz)
			if err != nil {
				writeLog(tz, "Row "+strconv.Itoa(rowNum)+": gagal parse waktu → "+err.Error())
			} else {
				intervalTS = parsed
				unixDT = parsed.Unix()
			}
		}

		// Parse semua parameter sensor
		sensorData := db.SensorData{
			Date:     intervalTS,
			Datetime: unixDT,
			PH:       toFloat(getValue("ph")),
			ORP:      toFloat(getValue("orp")),
			TDS:      toFloat(getValue("tds")),
			Conduct:  toFloat(getValue("conduct")),
			DO:       toFloat(getValue("do")),
			Salinity: toFloat(getValue("salinity")),
			NH3N:     toFloat(getValue("nh3n")),
			Battery:  toFloat(getValue("battery")),
			Depth:    toFloat(getValue("depth")),
			Flow:     toFloat(getValue("flow")),
			TFlow:    toFloat(getValue("tflow")),
			Turb:     toFloat(getValue("turb")),
			TSS:      toFloat(getValue("tss")),
			COD:      toFloat(getValue("cod")),
			BOD:      toFloat(getValue("bod")),
			NO3:      toFloat(getValue("no3")),
			WTemp:    toFloat(getValue("wtemp")),
			WPress:   toFloat(getValue("wpress")),
		}

		// Filter: hanya insert jika timestamp valid dan menit genap (% 2 == 0)
		if !intervalTS.IsZero() && intervalTS.Minute()%2 == 0 {
			if err := db.InsertData(deviceID, sensorData); err != nil {
				if errors.Is(err, db.ErrDuplicate) {
					// Data sudah ada di DB — normal jika file diproses ulang
					writeLog(tz, "Row "+strconv.Itoa(rowNum)+": dilewati (duplikat) "+intervalTS.Format("2006-01-02 15:04"))
				} else {
					// Error nyata: MySQL down, koneksi gagal, atau insert gagal
					processedOK = false
					writeLog(tz, "Row "+strconv.Itoa(rowNum)+": GAGAL insert "+intervalTS.Format("2006-01-02 15:04")+" → "+err.Error())
				}
			} else {
				writeLog(tz, "Row "+strconv.Itoa(rowNum)+": OK "+intervalTS.Format("2006-01-02 15:04"))
			}
		}
	}

	return processedOK
}

// headerIndexStr memformat header_index untuk logging
func headerIndexStr(m map[string]int) string {
	parts := make([]string, 0, len(m))
	for k, v := range m {
		parts = append(parts, k+"="+strconv.Itoa(v))
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

// StartScheduler menjalankan scheduler CSV yang aktif setiap menit tepat di detik ke-0.
// Dipanggil sebagai goroutine dari main.go.
func StartScheduler() {
	cfg, err := config.LoadConfig()
	if err != nil {
		log.Fatalf("[CSV] Gagal load config: %v", err)
	}

	tzName := cfg["timezone"]
	if tzName == "" {
		tzName = "Asia/Jakarta"
	}
	tz, err := time.LoadLocation(tzName)
	if err != nil {
		tz = time.UTC
	}

	deviceID := cfg["device_id"]

	writeLog(tz, "Service CSV aktif. Menunggu jadwal pembacaan file CSV...")

	for {
		now := time.Now().In(tz)
		// Hitung waktu sampai menit berikutnya (detik 0)
		nextMinute := now.Truncate(time.Minute).Add(time.Minute)
		time.Sleep(time.Until(nextMinute))

		// Reload config agar perubahan device_id/timezone diambil
		if cfg, err := config.LoadConfig(); err == nil {
			if d := cfg["device_id"]; d != "" {
				deviceID = d
			}
			if t := cfg["timezone"]; t != "" {
				if loc, err := time.LoadLocation(t); err == nil {
					tz = loc
				}
			}
		}

		prosesCsv(tz, deviceID)
	}
}
