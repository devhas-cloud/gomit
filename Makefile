# ─────────────────────────────────────────────────────────────────────────────
# gomit — Makefile
# Gunakan `make <target>` untuk menjalankan perintah yang diinginkan.
#
#   LOCAL  : make run          → go run . (AppDir = CWD otomatis)
#   DOCKER : make deploy       → build image + docker-compose up
# ─────────────────────────────────────────────────────────────────────────────

.PHONY: run build clean docker-build docker-up docker-down docker-restart deploy logs

# ── Local ─────────────────────────────────────────────────────────────────────

## Jalankan aplikasi lokal (AppDir = direktori project ini secara otomatis)
run:
	go run .

## Build binary lokal
build:
	go build -o gomit .

## Hapus binary hasil build
clean:
	rm -f gomit

# ── Docker ───────────────────────────────────────────────────────────────────

## Build image Docker tanpa cache
docker-build:
	mkdir -p logs csv config
	chmod 777 logs csv config
	docker-compose build --no-cache gomit

## Jalankan semua service Docker di background
docker-up:
	mkdir -p logs csv config
	docker-compose up -d

## Hentikan semua container
docker-down:
	docker-compose down

## Restart hanya service gomit (tanpa rebuild)
docker-restart:
	docker-compose restart gomit

## Build image + jalankan semua container (full deploy)
deploy: docker-build docker-up

# ── Utilities ─────────────────────────────────────────────────────────────────

## Tail semua log utama (lokal)
logs:
	tail -f logs/main.log logs/web.log logs/send.log logs/retry.log logs/has-send.log 2>/dev/null || \
	echo "File log belum ada. Jalankan aplikasi dulu."

## Tail log dari dalam container Docker
docker-logs:
	docker-compose logs -f gomit
