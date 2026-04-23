# txmit — Water Quality Monitoring System (WQMS)

Sistem monitoring kualitas air yang mengirimkan data sensor ke portal **HAS** dan **KLHK** secara otomatis.  
Dibangun dengan **Go 1.22**.

---

## Daftar Isi

1. [Arsitektur](#arsitektur)
2. [Persyaratan](#persyaratan)
3. [Instalasi & Build](#instalasi--build)
4. [Menjalankan Aplikasi](#menjalankan-aplikasi)
5. [Konfigurasi](#konfigurasi)
6. [Penggunaan Web Dashboard](#penggunaan-web-dashboard)
7. [API Endpoints](#api-endpoints)
8. [File Log](#file-log)
9. [Struktur Proyek](#struktur-proyek)

---

## Arsitektur

Binary tunggal (`txmit`) menjalankan 5 service secara bersamaan menggunakan goroutine:

```
txmit (single binary)
├── CSV Processor   — baca file CSV dari /app/csv tiap menit → MySQL tmp
├── HAS Sender      — kirim data ke HAS Portal API tiap menit
├── KLHK Send       — kirim data pending ke KLHK API tiap jam (menit=0)
├── KLHK Retry      — kirim ulang data retry pada menit target (default: 5,10,15)
└── Web Server      — HTTP API + dashboard frontend (default: port 5010)
```

**Alur Data:**
```
File CSV (FTP)
    ↓  [CSV Processor]
MySQL: tabel tmp
    ├──→ [HAS Sender]  →  HAS Portal API
    └──→ [KLHK Send]   →  KLHK SIMPONI API
              ↓ (gagal)
         status='retry'
              ↓
         [KLHK Retry] → KLHK SIMPONI API (ulang)
```

---

## Persyaratan

| Kebutuhan | Versi |
|-----------|-------|
| Go | 1.22+ |
| Docker | 20.10+ |
| Docker Compose | 2.x |
| MySQL | 8.0+  |

---

## Instalasi & Build

### Menggunakan Docker (Disarankan)

```bash
cd /path/to/txmit

# Build image Docker (multi-stage, binary statis)
docker-compose build

# Jalankan container
docker-compose up -d
```

### Build Manual (tanpa Docker)

```bash
# Pastikan Go 1.22+ sudah terinstal
go version

# Download semua dependensi
go mod tidy

# Build binary
go build -o txmit .

# Jalankan langsung
./txmit
```

---

## Menjalankan Aplikasi

### Docker Compose (Produksi)

```bash
# Jalankan semua service (txmit + database)
docker-compose up -d

# Lihat log real-time
docker-compose logs -f txmit

# Hentikan
docker-compose down
```

### Konfigurasi Volume CSV

Untuk membaca file CSV dari direktori FTP, edit `docker-compose.yml` dan uncomment:

```yaml
volumes:
  - /var/www/html/FTP:/app/csv   # ← uncomment ini
```

### Buka Dashboard

Setelah service berjalan, akses melalui browser:

```
http://localhost:5010
```

Login default:
- **Username:** `admin`
- **Password:** `has123456`

---

## Konfigurasi

Semua konfigurasi disimpan di `/app/config/config.db` (SQLite, dibuat otomatis) dan dapat diubah melalui halaman **Config** di dashboard.

### Parameter Utama

| Parameter | Default | Keterangan |
|-----------|---------|------------|
| `port_number_app` | `5010` | Port web server |
| `timezone` | `Asia/Jakarta` | Timezone pemrosesan data |
| `device_id` | `device_001` | ID perangkat sensor |
| `location_name` | — | Nama lokasi perangkat |

### Koneksi Database MySQL

| Parameter | Default | Keterangan |
|-----------|---------|------------|
| `db_host` | `127.0.0.1` | Host MySQL |
| `db_port` | `3306` | Port MySQL |
| `db_name` | `wqms` | Nama database |
| `db_user` | `root` | Username MySQL |
| `db_password` | — | Password MySQL |

### KLHK API

| Parameter | Default | Keterangan |
|-----------|---------|------------|
| `klhk_status` | `inactive` | `active` / `inactive` |
| `klhk_api_url` | — | URL endpoint KLHK SIMPONI |
| `klhk_token_url` | — | URL endpoint untuk ambil token JWT |
| `klhk_uid` | — | UID untuk JWT payload |
| `klhk_fields` | — | Parameter yang dikirim (pisah koma: `ph,do,tss`) |
| `klhk_target_minute` | `5,10,15` | Menit retry tiap jam |
| `klhk_max_dup_retry` | `3` | Batas maksimum percobaan ulang |

### HAS Portal API

| Parameter | Default | Keterangan |
|-----------|---------|------------|
| `has_status` | `inactive` | `active` / `inactive` |
| `has_api_url` | — | URL endpoint HAS API |
| `has_token_api` | — | API Key (header `X-API-Key`) |
| `has_fields` | — | Parameter yang dikirim |

---

## Penggunaan Web Dashboard

### Dashboard
Ringkasan statistik: total data, pending, retry, berhasil terkirim, dan waktu sinkronisasi terakhir.

### Config
Form pengaturan koneksi database, KLHK API, HAS API, dan informasi perangkat.

### Data
- **Pending Data** — data belum dikirim ke KLHK
- **Retry Data** — data gagal menunggu pengiriman ulang
- **KLHK Success** — riwayat pengiriman yang berhasil
- **All Data** — seluruh data dari tabel `data` dan `tmp`

### Kirim Manual
Dari halaman Pending Data atau Retry Data, gunakan tombol **Send Manual** / **Retry Manual** untuk memicu pengiriman tanpa menunggu jadwal otomatis.

### Logs
Lihat isi log per service langsung dari browser melalui halaman Logs.

---

## API Endpoints

Semua endpoint `/api/*` kecuali `/api/login` dan `/api/check-auth` memerlukan autentikasi (cookie session).

### Auth

| Method | Endpoint | Body / Keterangan |
|--------|----------|-------------------|
| POST | `/api/login` | `{username, password}` |
| POST | `/api/logout` | Hapus session aktif |
| GET | `/api/check-auth` | Cek status login |

### Config

| Method | Endpoint | Keterangan |
|--------|----------|------------|
| GET | `/api/config` | Ambil semua konfigurasi |
| POST | `/api/config` | Simpan perubahan konfigurasi |

### Data

| Method | Endpoint | Keterangan |
|--------|----------|------------|
| GET | `/api/data/pending` | Data pending (status NULL) |
| GET | `/api/data/retry` | Data retry |
| GET | `/api/data/klhk-success` | Data KLHK berhasil (10 terakhir) |
| GET | `/api/data/klhk-logs` | Semua log KLHK |
| GET | `/api/data/stats` | Statistik ringkasan |
| POST | `/api/data/filter` | Filter data `{table, date_from, date_to}` |
| POST | `/api/data/all` | UNION data+tmp `{date_from, date_to}` |

### Send & Retry

| Method | Endpoint | Keterangan |
|--------|----------|------------|
| GET | `/api/send/status` | Status modul send |
| POST | `/api/send/manual` | Kirim manual `{date_from?, date_to?}` |
| GET | `/api/retry/status` | Status modul retry |
| POST | `/api/retry/manual` | Retry manual `{date_from?, date_to?}` |
| POST | `/api/retry/filter` | Filter retry `{date_from, date_to}` |

### Logs

| Method | Endpoint | Keterangan |
|--------|----------|------------|
| GET | `/api/logs/:type` | Baca log: `web`, `main`, `send`, `retry`, `has-send` |

---

## File Log

Log tersimpan di `/app/logs/` (di-mount ke `./logs/` pada host):

| File | Service | Keterangan |
|------|---------|------------|
| `main.log` | CSV Processor | Log pemrosesan file CSV |
| `web.log` | Web Server | Log request API dan error |
| `send.log` | KLHK Send | Log pengiriman data ke KLHK |
| `retry.log` | KLHK Retry | Log pengiriman ulang ke KLHK |
| `has-send.log` | HAS Sender | Log pengiriman data ke HAS |

Untuk melihat log secara langsung:

```bash
# Semua log sekaligus
tail -f logs/*.log

# Log spesifik
tail -f logs/send.log
```

---

## Struktur Proyek

```
txmit/
├── main.go                     # Entry point, launcher goroutine
├── go.mod                      # Module & dependensi Go
├── go.sum                      # Checksum dependensi
├── Dockerfile                  # Multi-stage build Go → Alpine
├── docker-compose.yml          # Orchestrasi container
│
├── backend/
│   ├── config/
│   │   └── config.go           # SQLite config management
│   ├── db/
│   │   └── mysql.go            # MySQL connection, tabel, query helpers
│   ├── csv/
│   │   └── processor.go        # CSV file watcher & processor
│   ├── klhk/
│   │   ├── send.go             # KLHK send + shared helpers (JWT, payload)
│   │   └── retry.go            # KLHK retry scheduler
│   ├── has/
│   │   └── send.go             # HAS Portal sender
│   └── web/
│       └── server.go           # Gin HTTP server & semua API routes
│
└── frontend/                   # File statis web dashboard
    ├── index.html
    ├── login.html
    ├── config.html
    ├── logs.html
    ├── 404.html
    ├── css/
    ├── js/
    ├── sections/
    └── components/
```

### Schema Database

**SQLite** (`/app/config/config.db`) — konfigurasi aplikasi:
```
Tabel: config (id=1, single row)
Kolom: port_number_app, timezone, db_host, db_port, db_name, db_user,
       db_password, klhk_status, klhk_api_url, klhk_token_url, klhk_uid,
       klhk_fields, klhk_max_dup_retry, klhk_target_minute,
       has_status, has_api_url, has_token_api, has_fields, ...
```

**MySQL** — data sensor (dibuat otomatis saat startup):
```
Tabel: data      — data sensor yang telah diproses
Tabel: tmp       — antrian pengiriman ke KLHK (status: NULL / retry / sent)
Tabel: klhk_json_encode_success — riwayat pengiriman KLHK
```

---

## Catatan Teknis

- Build menggunakan `CGO_ENABLED=0` → binary sepenuhnya statis (tidak butuh shared library).
- `modernc.org/sqlite` digunakan sebagai driver SQLite murni Go (tanpa CGO).
- Setiap goroutine memiliki pemulihan otomatis — jika panic, service restart dalam 5 detik.
- Tabel MySQL dibuat otomatis saat pertama kali berjalan termasuk migrasi kolom.
- Session autentikasi disimpan di memori (in-memory map), tidak persisten antar restart.
