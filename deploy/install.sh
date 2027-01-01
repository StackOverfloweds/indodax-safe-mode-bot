#!/bin/bash
# Memasang rilis yang diunggah di sebelah skrip ini. Dijalankan di server oleh deploy.yml.
# Bila versi baru tidak berjalan, versi lama dipasang kembali: stop loss hanya dijaga selama bot hidup.
set -euo pipefail

NEW=$(cd "$(dirname "$0")" && pwd)
APP=${APP:-$HOME/safe-mode}
OLD=$APP/versi-lama
WAIT=${WAIT:-90}
export XDG_RUNTIME_DIR=${XDG_RUNTIME_DIR:-/run/user/$(id -u)}

[ -f "$NEW/bot" ] && [ -f "$NEW/prediction_service/app.py" ] || { echo "Rilis tidak lengkap."; exit 1; }
cd "$APP"

bot=false agent=false
cmp -s "$NEW/bot" bin/bot || bot=true
for f in "$NEW"/prediction_service/*; do
    cmp -s "$f" "prediction_service/$(basename "$f")" || agent=true
done

# Definisi layanan dan cadangan hasil belajar. Kegagalannya hanya diperingatkan, karena bot yang
# sudah terpasang tetap bisa berjalan tanpanya.
units() {
    local dir=$HOME/.config/systemd/user
    mkdir -p "$dir" && cp "$NEW"/layanan/* "$dir/" && systemctl --user daemon-reload &&
        systemctl --user enable -q safe-mode-pulihkan.service safe-mode-agent.service safe-mode-bot.service ||
        echo "::warning::Definisi layanan gagal dipasang."
}
backup() {
    systemctl --user enable -q --now safe-mode-pantau.timer || echo "::warning::Pemantau bot gagal dipasang."
    systemctl --user enable -q --now safe-mode-maju.timer || echo "::warning::Uji berjalan gagal dipasang."
    systemctl --user enable -q --now safe-mode-berita.timer || echo "::warning::Pengumpul berita gagal dipasang."
    systemctl --user enable -q --now safe-mode-cadangan.timer &&
        systemctl --user start safe-mode-cadangan.service &&
        echo "Cadangan hasil belajar tersimpan." || echo "::warning::Cadangan hasil belajar gagal dibuat."
}

units
$bot || $agent || { echo "Tidak ada perubahan program."; backup; exit 0; }

rm -rf "$OLD"
mkdir -p "$OLD/prediction_service"
if [ -f bin/bot ]; then # tidak ada di server yang baru disiapkan
    cp -p bin/bot "$OLD/bot"
    cp -p prediction_service/*.py prediction_service/requirements.txt "$OLD/prediction_service/"
fi

# put <folder rilis>. mv membuat pergantiannya utuh walau program sedang berjalan.
# "|| return" perlu karena set -e tidak berlaku di dalam if.
put() {
    if $agent; then
        if ! cmp -s "$1/prediction_service/requirements.txt" prediction_service/requirements.txt; then
            prediction_service/.venv/bin/pip install -q -r "$1/prediction_service/requirements.txt" || return 1
        fi
        cp "$1"/prediction_service/* prediction_service/ || return 1
    fi
    cp "$1/bot" bin/bot.baru && chmod 755 bin/bot.baru || return 1
    mv -f bin/bot.baru bin/bot
}

start() {
    if $agent; then systemctl --user restart safe-mode-agent || return 1; fi
    systemctl --user restart safe-mode-bot
}

value() { grep "^$1=" .env | tail -1 | cut -d= -f2-; }

# Sehat berarti API menjawab dan pemeriksaan pasar sudah berjalan setidaknya sekali.
healthy() {
    local end=$((SECONDS + WAIT))
    while [ $SECONDS -lt $end ]; do
        sleep 3
        systemctl --user is-active -q safe-mode-bot safe-mode-agent || continue
        printf 'header = "Authorization: Bearer %s"\n' "$(value API_TOKEN)" |
            curl -sf -m 5 -K - "http://$(value API_ADDR)/api/v1/status" 2>/dev/null |
            grep -qE '"cycle":\{"count":[1-9]' || continue
        if $agent; then curl -s -m 5 -o /dev/null "$(value DL_URL)/" || continue; fi
        return 0
    done
    return 1
}

if put "$NEW" && start && healthy; then
    echo "Terpasang. Bot dimulai ulang: ya, agen dimulai ulang: $($agent && echo ya || echo tidak)."
    backup
    exit 0
fi

echo "Versi baru tidak berjalan."
journalctl --user -u safe-mode-bot -u safe-mode-agent -n 15 --no-pager -o cat 2>/dev/null | cut -c1-200 || true
[ -f "$OLD/bot" ] || { echo "Tidak ada versi lama untuk dikembalikan."; exit 1; }
echo "Mengembalikan versi lama."
# Versi lama mungkin belum mengenal -pantau dan akan menjalankan bot kedua.
systemctl --user disable -q --now safe-mode-pantau.timer 2>/dev/null || true
put "$OLD" && start && healthy && echo "Versi lama berjalan lagi." || echo "BAHAYA: versi lama juga tidak berjalan."
exit 1
