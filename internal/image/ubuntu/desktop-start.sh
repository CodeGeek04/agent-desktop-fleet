#!/bin/sh
# Start the Ubuntu agent desktop. Idempotent: a second run starts only what is missing.
# Xvfb runs as root, as on the Debian desktop, so xdotool and scrot (run as root through smolvm
# exec) reach it. The session (xfwm4, xfce4-panel, Chrome) runs as the user adf, so Chrome
# keeps its sandbox and shows no --no-sandbox warning bar.
# Usage: desktop-start [WIDTHxHEIGHT]
set -eu

GEOMETRY="${1:-1280x800}"
export DISPLAY=:1

if ! pgrep -x Xvfb >/dev/null; then
  nohup Xvfb :1 -screen 0 "${GEOMETRY}x24" -nolisten tcp >/tmp/xvfb.log 2>&1 &
fi
i=0
until [ -S /tmp/.X11-unix/X1 ] || [ "$i" -ge 100 ]; do i=$((i + 1)); sleep 0.05; done
# Insurance in case Xvfb ever gets -auth (today it accepts every local client, so this changes
# nothing). It also stops the script early if X did not come up.
xhost +SI:localuser:adf >/dev/null

# One D-Bus session for the whole desktop; xfwm4 and the panel read their settings through it.
if ! pgrep -x -u adf dbus-daemon >/dev/null; then
  runuser -u adf -- dbus-launch > /tmp/adf-dbus.env
fi
as_adf() {
  # shellcheck disable=SC2046
  runuser -u adf -- env HOME=/home/adf USER=adf LOGNAME=adf DISPLAY=:1 \
    $(grep '^DBUS_SESSION_BUS_ADDRESS=' /tmp/adf-dbus.env) "$@"
}

pgrep -x xfwm4 >/dev/null || as_adf nohup xfwm4 --compositor=off >/tmp/xfwm4.log 2>&1 &
pgrep -x xfce4-panel >/dev/null || as_adf nohup xfce4-panel >/tmp/xfce4-panel.log 2>&1 &
if ! pgrep -x chrome >/dev/null; then
  profile=/home/adf/.config/google-chrome
  # Chrome is not running, so its singleton lock is stale. A desktop branched from the template
  # has another hostname, and Chrome refuses a lock taken on "another computer".
  rm -f "$profile/SingletonLock" "$profile/SingletonSocket" "$profile/SingletonCookie"
  # After any stop (smolvm stops do not shut Chrome down gracefully), mark the profile as
  # cleanly exited, so Chrome does not offer to restore pages.
  prefs="$profile/Default/Preferences"
  if [ -f "$prefs" ]; then
    runuser -u adf -- sed -i 's/"exit_type":"Crashed"/"exit_type":"Normal"/; s/"exited_cleanly":false/"exited_cleanly":true/' "$prefs"
  fi
  as_adf nohup google-chrome-stable --no-first-run --no-default-browser-check --password-store=basic \
    --hide-crash-restore-bubble --start-maximized about:blank >/tmp/chrome.log 2>&1 &
  # Give Chrome the keyboard once its window shows. It can map before xfwm4 manages it, and
  # then nothing has focus, so typed keys would go nowhere. Retry until the focus sticks.
  (
    i=0
    while [ "$i" -lt 100 ]; do
      w="$(xdotool search --onlyvisible --class google-chrome 2>/dev/null | head -n 1)"
      if [ -n "$w" ]; then
        xdotool windowactivate "$w" || true
        [ "$(xdotool getactivewindow 2>/dev/null)" = "$w" ] && break
      fi
      i=$((i + 1))
      sleep 0.1
    done
  ) >/dev/null 2>&1 &
fi

echo "desktop started on DISPLAY=:1 (${GEOMETRY})"
