// Package db mengelola koneksi MySQL dan semua operasi data ke database.
// Digunakan oleh semua service (csv, klhk, has, web).
package db

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"math"
	"strings"
	"time"

	"gomit/backend/config"

	_ "github.com/go-sql-driver/mysql" // driver MySQL
)

// ErrDuplicate adalah sentinel error yang dikembalikan InsertData ketika data sudah ada di DB.
// Gunakan errors.Is(err, db.ErrDuplicate) untuk membedakan duplikat dari error lain.
var ErrDuplicate = errors.New("data sudah ada (duplikat)")

// GetDSN membangun MySQL DSN (Data Source Name) dari konfigurasi
func GetDSN() (string, error) {
	cfg, err := config.LoadConfig()
	if err != nil {
		return "", err
	}
	// Format: user:pass@tcp(host:port)/dbname?parseTime=true&loc=Local
	dsn := fmt.Sprintf("%s:%s@tcp(%s:%s)/%s?parseTime=true&loc=Local",
		cfg["db_user"], cfg["db_password"],
		cfg["db_host"], cfg["db_port"], cfg["db_name"])
	return dsn, nil
}

// Open membuka koneksi MySQL baru berdasarkan konfigurasi saat ini
func Open() (*sql.DB, error) {
	dsn, err := GetDSN()
	if err != nil {
		return nil, err
	}
	return sql.Open("mysql", dsn)
}

// Init membuat semua tabel MySQL yang diperlukan jika belum ada.
// Dipanggil saat aplikasi pertama kali start.
func Init() error {
	db, err := Open()
	if err != nil {
		return fmt.Errorf("koneksi MySQL gagal: %w", err)
	}
	defer db.Close()

	// Tabel data: menyimpan data sensor yang sudah dikonfirmasi terkirim ke KLHK
	_, err = db.Exec("CREATE TABLE IF NOT EXISTS `data` (" +
		"id INT AUTO_INCREMENT PRIMARY KEY," +
		"device TEXT," +
		"`date` DATETIME," +
		"`datetime` BIGINT DEFAULT 0," +
		"pH FLOAT DEFAULT 0, orp FLOAT DEFAULT 0, tds FLOAT DEFAULT 0," +
		"conduct FLOAT DEFAULT 0, `do` FLOAT DEFAULT 0," +
		"salinity FLOAT DEFAULT 0, nh3n FLOAT DEFAULT 0, battery FLOAT DEFAULT 0," +
		"depth FLOAT DEFAULT 0, flow FLOAT DEFAULT 0, tflow FLOAT DEFAULT 0," +
		"turb FLOAT DEFAULT 0, tss FLOAT DEFAULT 0, cod FLOAT DEFAULT 0," +
		"bod FLOAT DEFAULT 0, no3 FLOAT DEFAULT 0, wtemp FLOAT DEFAULT 0," +
		"wpress FLOAT DEFAULT 0, status TEXT, keterangan TEXT," +
		"dateterkirim DATETIME, has INT DEFAULT 0" +
		")")
	if err != nil {
		return fmt.Errorf("buat tabel data: %w", err)
	}

	// Tabel tmp: staging data (status: NULL=pending, retry=gagal, terkirim=berhasil)
	_, err = db.Exec("CREATE TABLE IF NOT EXISTS `tmp` (" +
		"id INT AUTO_INCREMENT PRIMARY KEY," +
		"device TEXT," +
		"`date` DATETIME," +
		"`datetime` BIGINT DEFAULT 0," +
		"pH FLOAT DEFAULT 0, orp FLOAT DEFAULT 0, tds FLOAT DEFAULT 0," +
		"conduct FLOAT DEFAULT 0, `do` FLOAT DEFAULT 0," +
		"salinity FLOAT DEFAULT 0, nh3n FLOAT DEFAULT 0, battery FLOAT DEFAULT 0," +
		"depth FLOAT DEFAULT 0, flow FLOAT DEFAULT 0, tflow FLOAT DEFAULT 0," +
		"turb FLOAT DEFAULT 0, tss FLOAT DEFAULT 0, cod FLOAT DEFAULT 0," +
		"bod FLOAT DEFAULT 0, no3 FLOAT DEFAULT 0, wtemp FLOAT DEFAULT 0," +
		"wpress FLOAT DEFAULT 0, status TEXT, keterangan TEXT," +
		"dateterkirim DATETIME, has INT DEFAULT 0" +
		")")
	if err != nil {
		return fmt.Errorf("buat tabel tmp: %w", err)
	}

	// Tabel klhk_json_encode_success: log setiap percobaan pengiriman ke KLHK
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS klhk_json_encode_success (
		id INT AUTO_INCREMENT PRIMARY KEY,
		timestamp DATETIME,
		payload TEXT,
		response TEXT,
		date_send TEXT DEFAULT NULL,
		row_send INT DEFAULT 0,
		status BOOLEAN DEFAULT 0,
		category TEXT DEFAULT NULL
	)`)
	if err != nil {
		return fmt.Errorf("buat tabel klhk_json_encode_success: %w", err)
	}

	// Tambah kolom created_at ke tabel data jika belum ada
	var n int
	db.QueryRow("SELECT COUNT(*) FROM INFORMATION_SCHEMA.COLUMNS WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='data' AND COLUMN_NAME='created_at'").Scan(&n)
	if n == 0 {
		db.Exec("ALTER TABLE `data` ADD COLUMN created_at DATETIME DEFAULT CURRENT_TIMESTAMP")
	}

	// Tambah kolom created_at ke tabel tmp jika belum ada
	n = 0
	db.QueryRow("SELECT COUNT(*) FROM INFORMATION_SCHEMA.COLUMNS WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='tmp' AND COLUMN_NAME='created_at'").Scan(&n)
	if n == 0 {
		db.Exec("ALTER TABLE `tmp` ADD COLUMN created_at DATETIME DEFAULT CURRENT_TIMESTAMP")
	}

	// Tambah kolom category ke klhk_json_encode_success jika belum ada
	n = 0
	db.QueryRow("SELECT COUNT(*) FROM INFORMATION_SCHEMA.COLUMNS WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='klhk_json_encode_success' AND COLUMN_NAME='category'").Scan(&n)
	if n == 0 {
		db.Exec("ALTER TABLE klhk_json_encode_success ADD COLUMN category TEXT DEFAULT NULL")
	}

	// Tambah UNIQUE INDEX pada (device, date) di tabel tmp untuk cegah duplikat di level DB.
	// Ini juga menyelesaikan race condition TOCTOU antara CheckDuplicate dan InsertData.
	db.Exec("ALTER TABLE `tmp` ADD UNIQUE INDEX IF NOT EXISTS uq_tmp_device_date (device(100), `date`)")
	db.Exec("ALTER TABLE `data` ADD UNIQUE INDEX IF NOT EXISTS uq_data_device_date (device(100), `date`)")

	log.Println("[DB] Tabel MySQL berhasil diinisialisasi")
	return nil
}

// SensorData menyimpan semua parameter sensor yang dibaca dari CSV
type SensorData struct {
	Date     time.Time
	Datetime int64
	PH       *float64
	ORP      *float64
	TDS      *float64
	Conduct  *float64
	DO       *float64
	Salinity *float64
	NH3N     *float64
	Battery  *float64
	Depth    *float64
	Flow     *float64
	TFlow    *float64
	Turb     *float64
	TSS      *float64
	COD      *float64
	BOD      *float64
	NO3      *float64
	WTemp    *float64
	WPress   *float64
}

// toNullable mengkonversi *float64 ke nilai yang dapat disimpan di MySQL (nil jika NaN/nil)
func toNullable(v *float64) interface{} {
	if v == nil {
		return nil
	}
	if math.IsNaN(*v) || math.IsInf(*v, 0) {
		return nil
	}
	return *v
}

// CheckDuplicate memeriksa apakah data dengan device dan date yang sama sudah ada.
// Perbandingan hanya sampai menit (detik diabaikan), dicek di tabel tmp dan data.
func CheckDuplicate(device string, date time.Time) bool {
	db, err := Open()
	if err != nil {
		log.Printf("[DB] Gagal koneksi cek duplikat: %v", err)
		return false
	}
	defer db.Close()

	dateStr := date.Format("2006-01-02 15:04")
	for _, tbl := range []string{"tmp", "data"} {
		query := fmt.Sprintf(
			"SELECT COUNT(*) FROM `%s` WHERE device=? AND DATE_FORMAT(`date`, '%%Y-%%m-%%d %%H:%%i')=?", tbl)
		var count int
		if err := db.QueryRow(query, device, dateStr).Scan(&count); err == nil && count > 0 {
			return true
		}
	}
	return false
}

// InsertData memasukkan data sensor ke tabel tmp.
// Mengembalikan nil jika berhasil, ErrDuplicate jika sudah ada, atau error lain jika gagal koneksi/insert.
// UNIQUE INDEX di DB menjadi penjaga akhir terhadap race condition TOCTOU.
func InsertData(deviceID string, data SensorData) error {
	if CheckDuplicate(deviceID, data.Date) {
		return ErrDuplicate
	}

	conn, err := Open()
	if err != nil {
		return fmt.Errorf("koneksi MySQL gagal: %w", err)
	}
	defer conn.Close()

	query := "INSERT INTO `tmp` (device, `date`, `datetime`, pH, orp, tds, conduct, `do`, salinity, " +
		"nh3n, battery, depth, flow, tflow, turb, tss, cod, bod, no3, wtemp, wpress) " +
		"VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"

	_, err = conn.Exec(query,
		deviceID,
		data.Date, data.Datetime,
		toNullable(data.PH), toNullable(data.ORP), toNullable(data.TDS),
		toNullable(data.Conduct), toNullable(data.DO), toNullable(data.Salinity),
		toNullable(data.NH3N), toNullable(data.Battery), toNullable(data.Depth),
		toNullable(data.Flow), toNullable(data.TFlow), toNullable(data.Turb),
		toNullable(data.TSS), toNullable(data.COD), toNullable(data.BOD),
		toNullable(data.NO3), toNullable(data.WTemp), toNullable(data.WPress),
	)
	if err != nil {
		// MySQL error 1062 = Duplicate entry (UNIQUE constraint violated)
		// Tangani sebagai ErrDuplicate agar caller bisa membedakannya
		if strings.Contains(err.Error(), "1062") || strings.Contains(err.Error(), "Duplicate entry") {
			return ErrDuplicate
		}
		return fmt.Errorf("insert gagal: %w", err)
	}

	return nil
}

// InsertKLHKSuccess mencatat hasil setiap pengiriman data ke KLHK API
func InsertKLHKSuccess(timestamp time.Time, payload, response, dateSend string, rowSend int, status bool, category string) {
	db, err := Open()
	if err != nil {
		log.Printf("[DB] Gagal koneksi insert KLHK log: %v", err)
		return
	}
	defer db.Close()

	statusInt := 0
	if status {
		statusInt = 1
	}

	_, err = db.Exec(
		"INSERT INTO klhk_json_encode_success (timestamp, payload, response, date_send, row_send, status, category) VALUES (?,?,?,?,?,?,?)",
		timestamp, payload, response, dateSend, rowSend, statusInt, category,
	)
	if err != nil {
		log.Printf("[DB] Gagal insert KLHK log: %v", err)
	}
}

// QuoteCol memberi backtick pada nama kolom untuk keamanan query MySQL
func QuoteCol(col string) string {
	return "`" + col + "`"
}

// QuoteCols memberi backtick pada setiap nama kolom dalam slice
func QuoteCols(cols []string) []string {
	result := make([]string, len(cols))
	for i, c := range cols {
		result[i] = QuoteCol(c)
	}
	return result
}
