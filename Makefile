# Jalankan "make" untuk daftar perintah.
SHELL := /bin/bash
.DEFAULT_GOAL := help
DAYS ?= 365
N ?= 50
PY := prediction_service/.venv/bin/python

.PHONY: help setup token setup-dl build start paper stop restart status logs data train train-rl backtest test

help: ## Tampilkan daftar perintah
	@awk -F ':.*## ' '/^[a-z-]+:.*## /{printf "  make %-10s %s\n", $$1, $$2}' Makefile

setup: build ## Siapkan bot: buat .env bila belum ada, lalu build
	@scripts/service.sh env

token: ## Tampilkan token dashboard; dibuat di .env bila belum ada
	@scripts/service.sh token

setup-dl: ## Siapkan Python untuk deep learning (unduhan sekitar 500 MB)
	@scripts/service.sh venv

build:
	@mkdir -p bin
	@go build -o bin/ ./cmd/bot ./cmd/backtest

start: build ## Jalankan bot di latar belakang sesuai .env
	@scripts/service.sh start

paper: build ## Seperti start, tetapi selalu simulasi apa pun isi .env
	@DRY_RUN=true scripts/service.sh start

stop: ## Hentikan bot dengan rapi
	@scripts/service.sh stop

restart: build ## Hentikan lalu jalankan lagi sesuai .env
	@scripts/service.sh stop
	@scripts/service.sh start

status: ## Tampilkan keadaan bot
	@scripts/service.sh status

logs: ## Ikuti log bot (Ctrl+C untuk keluar; bot tetap berjalan)
	@touch data/bot.log && tail -n $(N) -f data/bot.log

data: build ## Unduh atau perbarui candle sejak 2019 (pertama kali sekitar 2 menit)
	@TRADING_PAIRS= TIMEFRAME_MINUTES=240 bin/backtest -from 2019-07-20 -download

train: ## Latih model prediksi gejolak dari candle yang sudah diunduh
	@test -x $(PY) || { echo "Jalankan dulu: make setup-dl"; exit 1; }
	@cd prediction_service && .venv/bin/python train.py

train-rl: data ## Unduh candle lalu latih agen reinforcement learning (sekitar 5 menit)
	@test -x $(PY) || { echo "Jalankan dulu: make setup-dl"; exit 1; }
	@cd prediction_service && .venv/bin/python train_rl.py

backtest: build ## Uji strategi pada data historis (DAYS=365)
	@bin/backtest -days $(DAYS)

test: ## Jalankan semua test
	@go vet ./... && go test -race ./...
	@if [ -x $(PY) ]; then cd prediction_service && .venv/bin/python -m unittest; else echo "test Python dilewati (make setup-dl)"; fi
