#!/bin/bash -e
# Install logfalcon into the image

INSTALL_DIR="/opt/logfalcon"
CONFIG_DIR="/etc/logfalcon"
LOG_DIR="/mnt/logfalcon-logs"
REPO_DIR="/tmp/logfalcon-src"

# Create bbsyncer system user (legacy name kept for compatibility)
if ! id bbsyncer &>/dev/null; then
    useradd --system --no-create-home --shell /sbin/nologin \
        --groups dialout bbsyncer 2>/dev/null || \
    useradd --system --no-create-home --shell /sbin/nologin bbsyncer
fi

# Add to gpio group if it exists
usermod -a -G gpio bbsyncer 2>/dev/null || true

# Install Go binary
mkdir -p "$INSTALL_DIR"

# Detect architecture and copy appropriate binary
ARCH=$(uname -m)
case "$ARCH" in
    armv6l|armv7l) BINARY_NAME="logfalcon-arm6" ;;
    aarch64)       BINARY_NAME="logfalcon-arm64" ;;
    *)             BINARY_NAME="logfalcon" ;;
esac

if [ -f "$REPO_DIR/bin/$BINARY_NAME" ]; then
    install -m 755 "$REPO_DIR/bin/$BINARY_NAME" "$INSTALL_DIR/logfalcon"
elif [ -f "$REPO_DIR/logfalcon" ]; then
    install -m 755 "$REPO_DIR/logfalcon" "$INSTALL_DIR/logfalcon"
else
    echo "ERROR: No logfalcon binary found in $REPO_DIR"
    exit 1
fi

install -m 644 "$REPO_DIR/LICENSE" "$INSTALL_DIR/LICENSE"

# Config
mkdir -p "$CONFIG_DIR"
if [[ ! -f "$CONFIG_DIR/logfalcon.toml" ]]; then
    cp "$REPO_DIR/config/logfalcon.toml" "$CONFIG_DIR/logfalcon.toml"
fi

# Log storage
mkdir -p "$LOG_DIR"
chown bbsyncer:bbsyncer "$LOG_DIR"
chmod 755 "$LOG_DIR"

# Config-apply script (replaces firstboot.sh — runs every boot, idempotent)
cp "$REPO_DIR/system/config-apply.sh" "$INSTALL_DIR/config-apply.sh"
chmod +x "$INSTALL_DIR/config-apply.sh"

# State directory for config-apply hash tracking
mkdir -p /var/lib/logfalcon

# Ownership
chown -R bbsyncer:bbsyncer "$CONFIG_DIR"
chmod 600 "$CONFIG_DIR/logfalcon.toml"

# ── Disable conflicting services ────────────────────────────────────────────
# This is an AP-only appliance. Several services fight hostapd for wlan0.
# Strategy: mask everything that manages Wi-Fi in client mode.
# Masking (symlink → /dev/null) beats any later `systemctl enable` call
# and survives pi-gen's export-image stage which can reinstall packages.

# wpa_supplicant — Wi-Fi client supplicant, fights hostapd for wlan0
rm -f /etc/systemd/system/multi-user.target.wants/wpa_supplicant.service
rm -f /etc/systemd/system/multi-user.target.wants/wpa_supplicant@wlan0.service
rm -f /etc/systemd/system/dbus-fi.w1.wpa_supplicant1.service
ln -sf /dev/null /etc/systemd/system/wpa_supplicant.service
ln -sf /dev/null /etc/systemd/system/wpa_supplicant@wlan0.service

# NetworkManager — Raspberry Pi OS Bookworm installs NM enabled by default.
# NM takes over wlan0 in managed/client mode, completely preventing hostapd
# from starting an AP. Must be masked, not just disabled.
rm -f /etc/systemd/system/multi-user.target.wants/NetworkManager.service
rm -f /etc/systemd/system/network-online.target.wants/NetworkManager-wait-online.service
rm -f /etc/systemd/system/multi-user.target.wants/ModemManager.service
rm -f /etc/systemd/system/dbus-org.freedesktop.ModemManager1.service
ln -sf /dev/null /etc/systemd/system/NetworkManager.service
ln -sf /dev/null /etc/systemd/system/NetworkManager-wait-online.service
ln -sf /dev/null /etc/systemd/system/ModemManager.service

# Leave userconfig.service enabled to consume the boot partition credentials.
# Lock both accounts even when restoring an older pi-gen base.
passwd -l root
passwd -l pi
systemctl disable ssh.service
if [ -f /lib/systemd/system/ssh.socket ]; then systemctl disable ssh.socket; fi

# Identity is generated on the installed device, never in the shared image.
touch /etc/logfalcon/identity.pending

install -m 755 /opt/logfalcon/logfalcon /opt/logfalcon/updater
install -d -m 755 /var/lib/logfalcon-update /var/lib/logfalcon-update/state /usr/share/logfalcon/update-keys
install -d -m 770 -o bbsyncer -g bbsyncer /var/lib/logfalcon-update/inbox
install -m 644 "$REPO_DIR/system/logfalcon-update.service" "$REPO_DIR/system/logfalcon-update.path" /etc/systemd/system/
install -m 644 "$REPO_DIR"/update-keys/release-*.pub /usr/share/logfalcon/update-keys/
systemctl enable logfalcon-update.service logfalcon-update.path

rm -rf "$REPO_DIR"
