// Package logrotate mengelola rotasi dan pembersihan file log otomatis.
// Berjalan di background dan memeriksa ukuran/umur log setiap jam.
package logrotate

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"txmit/backend/config"
)

const (
	// maxSizeBytes adalah batas ukuran per file log sebelum dirotasi (default: 10 MB)
	maxSizeBytes = 10 * 1024 * 1024

	// maxBackups adalah jumlah backup file log yang disimpan per service
	maxBackups = 5

	// maxAgeDays adalah umur maksimum file log backup sebelum dihapus (hari)
	maxAgeDays = 30
)

// logFiles adalah daftar nama file log yang dikelola
var logFiles = []string{
	"main.log",
	"web.log",
	"send.log",
	"retry.log",
	"has-send.log",
}

// rotate merotasi satu file log jika ukurannya melebihi maxSizeBytes.
// Strategi: rename web.log → web.log.2026-04-23T15:04, lalu buat file baru.
func rotate(logsDir, name string) {
	path := filepath.Join(logsDir, name)

	info, err := os.Stat(path)
	if err != nil || info.Size() < maxSizeBytes {
		return // file tidak ada atau belum perlu dirotasi
	}

	// Buat nama backup dengan timestamp
	ts := time.Now().Format("2006-01-02T15-04")
	backupPath := fmt.Sprintf("%s.%s", path, ts)

	if err := os.Rename(path, backupPath); err != nil {
		log.Printf("[logrotate] Gagal rename %s: %v", name, err)
		return
	}

	// Buat file baru kosong agar logger bisa langsung menulis
	f, err := os.Create(path)
	if err != nil {
		log.Printf("[logrotate] Gagal buat file baru %s: %v", name, err)
		return
	}
	f.Close()

	log.Printf("[logrotate] Rotasi: %s → %s (ukuran %.1f MB)", name, filepath.Base(backupPath), float64(info.Size())/1024/1024)
}

// cleanOld menghapus file backup lama berdasarkan usia (> maxAgeDays) dan jumlah (> maxBackups).
func cleanOld(logsDir, name string) {
	base := name + "."
	pattern := filepath.Join(logsDir, base+"*")

	matches, err := filepath.Glob(pattern)
	if err != nil || len(matches) == 0 {
		return
	}

	// Kumpulkan file backup (bukan file log utama)
	type backupFile struct {
		path    string
		modTime time.Time
	}
	var backups []backupFile
	for _, m := range matches {
		// Pastikan ini file backup, bukan file utama
		if !strings.Contains(filepath.Base(m), base) {
			continue
		}
		info, err := os.Stat(m)
		if err != nil {
			continue
		}
		backups = append(backups, backupFile{path: m, modTime: info.ModTime()})
	}

	// Urutkan dari terbaru ke terlama
	sort.Slice(backups, func(i, j int) bool {
		return backups[i].modTime.After(backups[j].modTime)
	})

	now := time.Now()
	for i, b := range backups {
		tooOld := now.Sub(b.modTime) > time.Duration(maxAgeDays)*24*time.Hour
		tooMany := i >= maxBackups

		if tooOld || tooMany {
			if err := os.Remove(b.path); err != nil {
				log.Printf("[logrotate] Gagal hapus backup %s: %v", filepath.Base(b.path), err)
			} else {
				reason := "terlalu lama"
				if tooMany {
					reason = "melebihi batas backup"
				}
				log.Printf("[logrotate] Hapus backup: %s (%s)", filepath.Base(b.path), reason)
			}
		}
	}
}

// runOnce menjalankan satu siklus pemeriksaan semua log
func runOnce(logsDir string) {
	for _, name := range logFiles {
		rotate(logsDir, name)
		cleanOld(logsDir, name)
	}
}

// StartScheduler menjalankan log rotator yang aktif setiap jam.
// Dipanggil sebagai goroutine dari main.go.
func StartScheduler() {
	logsDir := config.AppDir + "/logs"

	log.Printf("[logrotate] Service aktif (max: %d MB/file, %d backup, %d hari)",
		maxSizeBytes/1024/1024, maxBackups, maxAgeDays)

	// Periksa langsung saat startup
	runOnce(logsDir)

	// Periksa setiap jam
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for range ticker.C {
		runOnce(logsDir)
	}
}
