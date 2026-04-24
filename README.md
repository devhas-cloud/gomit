# txmit — Water Quality Monitoring System (WQMS)

Sistem *monitoring* kualitas air (WQMS) berupa *backend service* yang memproses hasil rekaman sensor (dari file CSV) dan mendistribusikannya secara otomatis ke portal Server.  
Dibangun menggunakan **Go 1.22**.

---

## Daftar Isi
1. [Tentang Proyek](#tentang-proyek)
2. [Arsitektur & Alur Program](#arsitektur--alur-program)
3. [Struktur Folder](#struktur-folder)
4. [Persyaratan Sistem](#persyaratan-sistem)
5. [Instalasi & Penggunaan](#instalasi--penggunaan)
6. [Konfigurasi via Dashboard](#konfigurasi-via-dashboard)
7. [API & Logging](#api--logging)

---

## Tentang Proyek
- **Jenis Proyek**: *Backend Service* dengan *Background Scheduler* yang terintegrasi *Web Dashboard* MVC statis & REST API bawaan.
- **Target User**: Operator pabrik, teknisi lingkungan industri, dan pengelola IPAL (Instalasi Pengolahan Air Limbah) yang diwajibkan menyinkronkan data *Water Quality* mereka ke server pusat.
- **Fitur Utama**:
  - Auto-polling file CSV per menit dari direktori yang ditentukan (umumnya *output* FTP alat sensor fisik).
  - Mekanisme *Queuing* data tangguh menggunakan *MySQL*.
  - Sinkronisasi REST ke endpoint API **HAS** & **KLHK SIMPONI** (berikut sistem Payload Authentication/JWT).
  - Mekanisme *autoclean* & rotasi otomatis file log (maksimum 10 MB per log).
  - *Web UI Dashboard* untuk memantau data, memicu paksa (*manual trigger*) pengiriman/retry, dan mengubah konfigurasi target API.

## Arsitektur & Alur Program
Binary `txmit` mengeksekusi 5 *background worker* (goroutine) dan 1 HTTP server berjalan konkuren di *single process*:

1. **CSV Processor**: Membaca file CSV di subfolder `csv/` setiap 1 menit, mengekstrak data sensor, dan menyimpannya ke MySQL (`tmp`).
2. **HAS Sender**: Menarik antrian di `tmp` yang belum dikirim ke HAS, lalu mengirim ke API Portal HAS setiap menit.
3. **KLHK Send**: Mengirim rilis rutin (antrian dengan status `pending`) ke API KLHK tepat di menit ke-`0` pada setiap jamnya.
4. **KLHK Retry**: Jika transmisi ke KLHK gagal, status akan berubah menjadi `retry`. Sistem akan otomatis mencoba pengiriman ulang hanya pada interval menit target (Contoh: `5, 10, 15`).
5. **Log Rotator**: Memantau kapasitas output ukuran seluruh modul log aplikasi. Melakukan rotasi historis jika log `> 10 MB`. 
6. **Web Server**: Menjadi *host* untuk Frontend statis dan melayani REST API di *port default* `5010`.

## Struktur Folder
Berikut adalah arsitektur struktur kode sumber pada modul sistem:

```text
txmit/
├── backend/              # Inti Sistem & Worker Services
│   ├── config/           # Resolusi AppDir dinamis & koneksi pengaturan SQLite 
│   ├── csv/              # File watcher & ekstraktor variabel sensor (parser)
│   ├── db/               # Koneksi MySQL & Auto-migrasi tabel data
│   ├── has/              # Modul HTTP Sender menuju infrastruktur HAS Portal
│   ├── klhk/             # Scheduler KLHK (JWT generator, packager & retry engine)
│   ├── logrotate/        # Manajemen kapasitas log terproteksi
│   └── web/              # Gin HTTP Router, Dashboard Engine & Manajemen Sesi
├── frontend/             # Laman Administratif Statis (HTML, Dashboard CSS, Vanilla JS)
├── main.go               # Entry Point Aplikasi & Launcher Goroutine
├── docker-compose.yml    # Orkestrasi Container untuk koneksi Web & Database
├── Dockerfile            # Resep rilis Alpine multi-stage build (No CGO)
├── Makefile              # Jalan pintas development (run, build, docker-up, db, logs)
└── .env.example          # Tata dasar file environment override lokasi AppDir
```

> **Catatan Direktori Runtime:** Konfigurasi database (`config/config.db`), sumber data CSV (`csv/`), dan histori log eksekusi (`logs/`) tidak dipaksa kaku. Skema resolusi `AppDir` akan menyesuaikan otomatis target (CWD ketika lokal *"go run ."*, dan root `/app/` ketika berjalan di *Docker*). 

## Persyaratan Sistem
- **Go** (Minimal versi 1.22) *untuk pengembangan/build lokal.*
- **Docker** & **Docker Compose** *(Rekomendasi untuk produksi isolasi).*
- **MySQL 8.0+** *(Otomatis hidup jika menggunakan arsitektur Docker Compose di atas).*

---

## Instalasi & Penggunaan

Sistem dibekali mekanisme resolusi folder `AppDir` cerdas. Menjalannya via lokal (CWD) atau via kontainer tidak memerlukan setup kaku.

### 1. Menjalankan via Docker (Produksi Berkala)
Sangat terstandarisasi untuk mengisolasi service API Go dengan Database MySQL.

```bash
# Build binary otomatis dengan docker-compose
make deploy

# Atau menggunakan command manual:
# docker-compose up --build -d
```
Setelah berjalan, semua file input cukup diarahkan atau di-*drop* ke direktori `./csv/` host.
Untuk mengawasi performa log dari container:
```bash
make docker-logs
```

### 2. Menjalankan secara Lokal
Berguna jika MySQL telah dikelola di server terpisah dan Anda hanya ingin testing atau iterasi lokal.

```bash
# 1. Unduh Go module
go mod tidy

# 2. (Opsional) Jika direktori aplikasi terpisah, override env manual:
cp .env.example .env

# 3. Jalankan service (Otomatis mendeteksi MySQL di localhost:3306)
make run
# Alternatif: go run .
```

---

## Konfigurasi via Dashboard 
Sebagian besar konfigurasi (selain koneksi string database di docker / variabel AppDir) tidak dikunci di berkas `.env`, melainkan dikendalikan secara transaksional di database **SQLite** (`config/config.db`).  
Pengaturan bisa diganti kapan saja agar integrasi tidak mengalami *downtime*.

1. Akses web aplikasi: `http://localhost:5010`
2. **Login default**: Pengguna: `admin` | Sandi: `admin`
3. Tuju menu **Config** via Sidebar:
   - **Database Host**: Pengaturan IP dan Username MySQL (wajib sinkron dengan target server/docker db).
   - **Profil Pengirim**: ID Perangkat, Garis Lintang/Bujur Sensor, dan Label Lokasi SPARING.
   - **Service API & Auth**: Togel On/Off, Endpoint URL, Secret Token API, target menit untuk repetisi koneksi, serta parameter-sensor apa saja yang akan dirangkum.

## API & Logging

### Struktur Log Terproteksi
Sistem dipecah membuang laporan konsol ke beberapa stream yang berbeda (sudah dijamin rotasinya via limitasi ukuran `logrotate.go`):
- Akses semua gabungan modul log via CLI Lokal:  
  `make logs`
- Log File spesifik (bisa diintip *live* melalui UI **Dashboard web > halaman Logs**):
  - `main.log`: Log alur utilitas input, utilitas core goroutine & sinkronisasi CSV.
  - `web.log`: Eksepsi web server, UI request klien, session. 
  - `send.log` / `retry.log`: Transaksi interaksi HTTPS & error *payload* di server instansi KLHK.
  - `has-send.log`: Transaksi khusus untuk layanan swasta infrastruktur HAS.

### Rute Administratif Utama
*Web backend server* (`backend/web/server.go`) telah dilindungi cookie session. Beberapa fungsional utama REST *internal-dashboard*:
- `GET /api/stats` : Menampilkan ringkasan baris data yang mengantri (pending, retry) dan sukses direkam.
- `POST /api/send/manual` : Mem-bypaas logika timer sistem dengan memaksa kirim sisa tumpukan antrian secara manual ke instansi tujuan.
- `POST /api/retry/manual` : Memerintah engine modul untuk mengulangi baris-baris data `retry` secara spesifik, tanpa tunduk pada hitungan target waktu.
- `GET /api/logs/:type` : Pipa keluaran murni log *realtime* aplikasi.# txmit — Water Quality Monitoring System (WQMS)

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
- **Password:** `admin`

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
