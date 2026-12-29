#!/usr/bin/env bash
# Mengelola proses bot dan layanan agen. Dipanggil lewat Makefile.
set -euo pipefail
cd "$(dirname "$0")/.."
ROOT=$PWD
RUN=data/run
DL_DIR=prediction_service
DL_PORT=${DL_PORT:-8000}

bot_cmd="$ROOT/bin/bot"
dl_cmd="$ROOT/$DL_DIR/app.py"

# pid <nama>: mencetak PID bila proses itu memang milik kita dan masih hidup.
# Perintahnya ikut dicocokkan karena nomor PID bisa dipakai ulang program lain.
pid() {
	local p cmd=$bot_cmd
	[ "$1" = dl ] && cmd=$dl_cmd
	p=$(cat "$RUN/$1.pid" 2>/dev/null) || return 1
	[[ $p =~ ^[0-9]+$ ]] && [[ $(ps -o args= -p "$p" 2>/dev/null) == *"$cmd"* ]] && echo "$p"
}

launch() { # nama, log, perintah...
	local name=$1 log=$2
	shift 2
	mkdir -p "$RUN"
	nohup "$@" >>"$log" 2>&1 </dev/null &
	echo $! >"$RUN/$name.pid"
}

# alive memeriksa proses yang baru saja diluncurkan. Tidak memakai pid karena sesaat setelah
# launch, nama prosesnya masih milik skrip ini.
alive() { kill -0 "$(cat "$RUN/$1.pid")" 2>/dev/null; }

# rotate memindahkan log yang melebihi 10 MB; hanya satu salinan lama yang disimpan.
rotate() {
	mkdir -p data && touch "$1"
	if [ "$(wc -c <"$1")" -gt 10485760 ]; then mv "$1" "$1.1" && touch "$1"; fi
}

halt() { # nama, label, batas detik
	local p
	if ! p=$(pid "$1"); then
		echo "$2 tidak berjalan"
		rm -f "$RUN/$1.pid"
		return
	fi
	kill -TERM "$p"
	for ((i = 0; i < $3 * 5; i++)); do
		pid "$1" >/dev/null || { rm -f "$RUN/$1.pid"; echo "$2 berhenti"; return; }
		sleep 0.2
	done
	echo "$2 (PID $p) belum berhenti setelah $3 detik; periksa log. Tidak dipaksa agar order tidak tertinggal." >&2
	return 1
}

start_dl() {
	pid dl >/dev/null && return
	[ -x "$DL_DIR/.venv/bin/python" ] && { [ -f "$DL_DIR/model/agent.npz" ] || [ -f "$DL_DIR/model/forecast240.npz" ] || [ -f "$DL_DIR/model/meta.json" ]; } || return 1
	rotate data/dl.log
	DL_PORT=$DL_PORT launch dl data/dl.log "$ROOT/$DL_DIR/.venv/bin/python" "$dl_cmd"
	for ((i = 0; i < 100; i++)); do
		alive dl || break
		if curl -sf -m 2 "http://127.0.0.1:$DL_PORT/health" >/dev/null; then
			echo "layanan agen berjalan (PID $(pid dl))"
			return
		fi
		sleep 0.3
	done
	echo "layanan agen gagal berjalan, bot berjalan tanpanya; lihat data/dl.log" >&2
	return 1
}

start() {
	if pid bot >/dev/null; then
		echo "bot sudah berjalan (PID $(pid bot))"
		return
	fi
	[ -f .env ] || { echo "Jalankan dulu: make setup" >&2; exit 1; }
	if start_dl && ! grep -qE '^[[:space:]]*(export[[:space:]]+)?DL_URL[[:space:]]*[=:][[:space:]]*[^[:space:]#]' .env; then
		export DL_URL=${DL_URL:-http://127.0.0.1:$DL_PORT}
	fi
	rotate data/bot.log
	local from=$(($(wc -l <data/bot.log) + 1)) # hanya tampilkan log dari start ini
	launch bot data/bot.log "$bot_cmd"
	for ((i = 0; i < 15; i++)); do
		sleep 0.2
		if ! alive bot; then
			echo "bot gagal berjalan:" >&2
			tail -n +"$from" data/bot.log >&2
			rm -f "$RUN/bot.pid"
			halt dl "layanan agen" 10 >&2
			exit 1
		fi
	done
	echo "bot berjalan (PID $(pid bot)); lihat: make status, make logs"
	tail -n +"$from" data/bot.log
}

status() {
	local p
	if p=$(pid bot); then
		echo "bot: berjalan (PID $p, selama $(ps -o etime= -p "$p" | tr -d ' '))"
	else
		echo "bot: berhenti"
	fi
	if p=$(pid dl); then echo "layanan agen: berjalan (PID $p)"; else echo "layanan agen: berhenti"; fi
	local next blocked slow left
	if read -r next blocked slow 2>/dev/null <data/ratelimit; then
		left=$((blocked / 1000 - $(date +%s)))
		if [ "$left" -gt 0 ]; then
			echo "PERHATIAN: IP diblokir Indodax, sisa $((left / 60 + 1)) menit; stop loss tidak terpantau"
		fi
	fi
	if [ -f data/bot.log ]; then
		echo "log terakhir:"
		tail -n 8 data/bot.log
	fi
}

make_env() {
	if [ -f .env ]; then
		echo ".env sudah ada, tidak diubah. Pengaturan terbaru: .env.example"
		return
	fi
	local token
	token=$(od -An -N32 -tx1 /dev/urandom | tr -d ' \n')
	(umask 077 && sed "s/^API_TOKEN=$/API_TOKEN=$token/" .env.example >.env)
	echo ".env dibuat dalam mode simulasi. Jalankan: make start"
}

token() {
	[ -f .env ] || { echo "Jalankan dulu: make setup" >&2; exit 1; }
	local t
	t=$(sed -nE 's/^[[:space:]]*(export[[:space:]]+)?API_TOKEN[[:space:]]*=[[:space:]]*["'"'"']?([^"'"'"'[:space:]#]+).*/\2/p' .env | tail -n 1)
	if [ -z "$t" ]; then
		t=$(od -An -N32 -tx1 /dev/urandom | tr -d ' \n')
		# Baris kosong lama dihapus agar tidak ada dua API_TOKEN.
		local rest
		rest=$(grep -vE '^[[:space:]]*(export[[:space:]]+)?API_TOKEN[[:space:]]*=' .env || true)
		printf '%s\n\nAPI_TOKEN=%s\n' "$rest" "$t" >.env
		echo "API_TOKEN ditambahkan ke .env. Muat ulang bot: make stop, lalu make start atau make paper" >&2
	fi
	echo "$t"
}

venv() {
	cd "$DL_DIR"
	if [ ! -x .venv/bin/python ]; then
		if command -v uv >/dev/null; then
			uv venv -q --python 3.12 .venv
		else
			local py=""
			for v in 3.13 3.12 3.11; do command -v "python$v" >/dev/null && { py=python$v; break; }; done
			[ -n "$py" ] || { echo "Butuh Python 3.11-3.13 atau uv (https://docs.astral.sh/uv)" >&2; exit 1; }
			"$py" -m venv .venv
		fi
	fi
	if command -v uv >/dev/null; then
		uv pip install -q --python .venv/bin/python -r requirements.txt
	else
		.venv/bin/python -m pip install -q -r requirements.txt
	fi
	echo "Python siap. Berikutnya: make train-rl"
}

case "${1:-}" in
env) make_env ;;
token) token ;;
venv) venv ;;
start) start ;;
stop)
	halt bot bot 90
	halt dl "layanan agen" 10
	;;
status) status ;;
*) echo "pemakaian: scripts/service.sh env|token|venv|start|stop|status" >&2; exit 2 ;;
esac
