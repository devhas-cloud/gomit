// txmit - Water Quality Monitoring System (WQMS)
// Entry point utama yang menjalankan semua service sebagai goroutine dalam satu proses.
//
// Service yang dijalankan:
//   - CSV Processor  : membaca file CSV dari /app/csv setiap menit
//   - HAS Sender     : mengirim data ke HAS API setiap menit
//   - KLHK Send      : mengirim data pending ke KLHK API setiap jam (menit=0)
//   - KLHK Retry     : mengirim ulang data retry ke KLHK pada menit target
//   - Web Server     : HTTP API + dashboard frontend
package main

import (
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"txmit/backend/config"
	"txmit/backend/csv"
	"txmit/backend/db"
	"txmit/backend/has"
	"txmit/backend/klhk"
	"txmit/backend/logrotate"
	"txmit/backend/web"
)

func main() {
	// Buat semua direktori yang diperlukan (di AppDir: /app atau override APP_DIR)
	os.MkdirAll(config.AppDir+"/logs", 0755)
	os.MkdirAll(config.AppDir+"/csv", 0755)
	os.MkdirAll(config.AppDir+"/config", 0755)

	log.Println("[txmit] Memulai aplikasi...")

	// Inisialisasi konfigurasi default (buat SQLite jika belum ada)
	cfg, err := config.LoadConfig()
	if err != nil {
		log.Fatalf("[txmit] Gagal load config: %v", err)
	}

	// Inisialisasi tabel MySQL (data, tmp, klhk_json_encode_success)
	if err := db.Init(); err != nil {
		log.Printf("[txmit] Peringatan: gagal inisialisasi MySQL: %v", err)
		log.Printf("[txmit] Service tetap berjalan. Pastikan MySQL siap sebelum data masuk.")
	}

	// Jalankan setiap service sebagai goroutine dengan pemulihan otomatis jika panic
	go runWithRecover("CSV Processor", csv.StartScheduler)
	go runWithRecover("HAS Sender", has.StartScheduler)
	go runWithRecover("KLHK Send", klhk.StartSendScheduler)
	go runWithRecover("KLHK Retry", klhk.StartRetryScheduler)
	go runWithRecover("Log Rotator", logrotate.StartScheduler)

	// Tentukan port dari konfigurasi
	port := cfg["port_number_app"]
	if port == "" {
		port = "5010"
	}

	// Tangkap sinyal OS untuk shutdown bersih
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	// Jalankan web server di goroutine terpisah
	go func() {
		web.StartServer(port)
	}()

	log.Printf("[txmit] Semua service berjalan. Web server di port %s", port)
	log.Printf("[txmit] Tekan Ctrl+C untuk berhenti.")

	// Tunggu sinyal shutdown
	<-quit
	log.Println("[txmit] Menerima sinyal shutdown. Menghentikan aplikasi...")
}

// runWithRecover menjalankan fungsi dengan pemulihan otomatis jika terjadi panic.
// Service akan di-restart setelah 5 detik jika berhenti karena alasan apapun.
func runWithRecover(name string, fn func()) {
	for {
		func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("[%s] Panic: %v - akan restart dalam 5 detik", name, r)
				}
			}()
			fn()
		}()
		log.Printf("[%s] Service berhenti - restart dalam 5 detik", name)
		time.Sleep(5 * time.Second)
	}
}
