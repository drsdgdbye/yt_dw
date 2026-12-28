#!/bin/bash
# Запускается только администратором из проверенной копии deploy/.
set -euo pipefail
cd "$(dirname "$0")"
dst=/usr/local/libexec/yt_dw
state=/var/lib/yt_dw-deploy
install -d -m 755 "$dst"
install -d -m 700 "$state" "$state/docker"
test -x "$dst/cosign"
test -s /etc/yt_dw/runtime.env
if ! id deploy-yt-dw >/dev/null 2>&1; then
    useradd --system --user-group --home-dir /var/lib/deploy-yt-dw --shell /bin/sh deploy-yt-dw
fi
test "$(id -Gn deploy-yt-dw)" = deploy-yt-dw
install -d -o root -g root -m 755 /var/lib/deploy-yt-dw /var/lib/deploy-yt-dw/.ssh
install -m 755 deploy.py "$dst/deploy"
install -m 755 gateway request "$dst/"
install -m 644 yt-dw-recover.service /etc/systemd/system/
if [[ ! -e $state/state.json ]]; then
    image=$(docker inspect -f '{{.Config.Image}}' yt_dw)
    test "$image" = ghcr.io/drsdgdbye/yt_dw@sha256:d739c22b0894799eecaeccac9e0a6fc699884910d3fba13c01714be757da4bef
    printf '{"current":["v1.3.3","%s","53917ce797ff3191a05942d5e4e854f9a2f016f1"],"highest":"v1.3.3"}\n' "${image#*@}" > "$state/state.json"
fi
printf '%s\n' 'deploy-yt-dw ALL=(root) NOPASSWD: NOSETENV: /usr/local/libexec/yt_dw/request ""' > "$state/sudoers"
visudo -cf "$state/sudoers"
install -m 440 "$state/sudoers" /etc/sudoers.d/deploy-yt-dw
systemctl daemon-reload
systemctl enable yt-dw-recover.service
