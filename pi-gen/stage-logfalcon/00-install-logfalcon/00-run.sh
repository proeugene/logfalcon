#!/bin/bash -e
# This host-side stage supplies headless credentials for fresh images only.
# The default password is discarded. An operator can replace userconf.txt
# and add an ssh marker on the boot partition before first boot.

# Copy source code into chroot for installation
# BASE_DIR is exported by pi-gen's build.sh and points to the pi-gen root.
# The CI workflow and local build.sh copy the project source to logfalcon-src/.
REPO_ROOT="${BASE_DIR}/logfalcon-src"

if [ ! -d "${REPO_ROOT}" ]; then
    echo "ERROR: logfalcon source not found at ${REPO_ROOT}"
    echo "Ensure the project source is copied into the pi-gen directory before building."
    exit 1
fi

mkdir -p "${ROOTFS_DIR}/tmp/logfalcon-src"
mkdir -p "${ROOTFS_DIR}/opt/logfalcon"
# Copy source (exclude .git, pi-gen, etc.)
rsync -a --exclude='.git' --exclude='pi-gen' \
    "${REPO_ROOT}/" "${ROOTFS_DIR}/tmp/logfalcon-src/"

# Copy systemd units
install -m 644 "${REPO_ROOT}/system/logfalcon@.service" "${ROOTFS_DIR}/etc/systemd/system/"
install -m 644 "${REPO_ROOT}/system/logfalcon-web.service" "${ROOTFS_DIR}/etc/systemd/system/"
install -m 644 "${REPO_ROOT}/system/logfalcon-config-apply.service" "${ROOTFS_DIR}/etc/systemd/system/"
install -m 644 "${REPO_ROOT}/system/logfalcon-wifi-init.service" "${ROOTFS_DIR}/etc/systemd/system/"
install -m 644 "${REPO_ROOT}/system/logfalcon-boot-led.service" "${ROOTFS_DIR}/etc/systemd/system/"
install -m 644 "${REPO_ROOT}/system/logfalcon-ready-led.service" "${ROOTFS_DIR}/etc/systemd/system/"

for unit in logfalcon-runtime.service logfalcon-diagnostics.service logfalcon-diagnostics-export.service logfalcon-diagnostics-export.timer logfalcon-shutdown.service; do
    install -m 644 "${REPO_ROOT}/system/$unit" "${ROOTFS_DIR}/etc/systemd/system/"
done
install -m 755 "${REPO_ROOT}/system/wifi-init.sh" "${ROOTFS_DIR}/opt/logfalcon/wifi-init.sh"

# Copy journald drop-in (SD card protection)
mkdir -p "${ROOTFS_DIR}/etc/systemd/journald.conf.d" "${ROOTFS_DIR}/var/log/journal"
install -m 644 "${REPO_ROOT}/system/journald.conf" "${ROOTFS_DIR}/etc/systemd/journald.conf.d/logfalcon.conf"

# Copy boot LED heartbeat script
install -m 755 "${REPO_ROOT}/system/logfalcon-boot-led.sh" "${ROOTFS_DIR}/opt/logfalcon/boot-led.sh"

# Copy config-apply script (replaces firstboot.sh)
install -m 755 "${REPO_ROOT}/system/config-apply.sh" "${ROOTFS_DIR}/opt/logfalcon/config-apply.sh"

# Copy health check script
install -m 755 "${REPO_ROOT}/scripts/healthcheck.sh" "${ROOTFS_DIR}/opt/logfalcon/healthcheck.sh"

# Copy udev rule
install -m 644 "${REPO_ROOT}/system/99-betaflight-fc.rules" "${ROOTFS_DIR}/etc/udev/rules.d/"

# Allow bbsyncer to restart hostapd via systemctl (needed for web settings save)
mkdir -p "${ROOTFS_DIR}/etc/polkit-1/rules.d"
install -m 644 "${REPO_ROOT}/system/50-logfalcon.rules" "${ROOTFS_DIR}/etc/polkit-1/rules.d/50-logfalcon-hostapd.rules"

# Copy boot config (fresh image; never replace an existing operator edit).
if [[ ! -f "${ROOTFS_DIR}/boot/firmware/logfalcon-config.txt" && ! -f "${ROOTFS_DIR}/boot/logfalcon-config.txt" ]]; then
install -m 644 "${REPO_ROOT}/boot/logfalcon-config.txt" "${ROOTFS_DIR}/boot/firmware/" 2>/dev/null || \
install -m 644 "${REPO_ROOT}/boot/logfalcon-config.txt" "${ROOTFS_DIR}/boot/"
fi

# --- Bookworm headless: pre-create userconf.txt so userconf-pi skips the wizard ---
# This is the official Bookworm mechanism for headless user setup.
# Without this, the Pi shows an interactive "enter username" prompt on first boot.
BOOT_DIR="${ROOTFS_DIR}/boot/firmware"
[ -d "$BOOT_DIR" ] || BOOT_DIR="${ROOTFS_DIR}/boot"
# Fail closed if entropy generation or hashing fails. Only the hash reaches disk.
HASHED=$(set -o pipefail; openssl rand -hex 32 | openssl passwd -6 -stdin)
[[ $HASHED =~ ^\$6\$[./0-9A-Za-z]{1,16}\$[./0-9A-Za-z]{86}$ ]] || {
    echo "ERROR: failed to generate headless credentials" >&2
    exit 1
}
printf 'pi:%s\n' "$HASHED" > "$BOOT_DIR/userconf.txt"
unset HASHED

# Enable services in chroot
on_chroot << CHEOF
systemctl enable logfalcon-web.service
systemctl enable logfalcon-config-apply.service
systemctl enable logfalcon-wifi-init.service
systemctl enable logfalcon-boot-led.service
systemctl enable logfalcon-runtime.service
systemctl enable logfalcon-ready-led.service
systemctl enable logfalcon-diagnostics.service
systemctl enable logfalcon-diagnostics-export.timer
systemctl unmask hostapd
systemctl enable hostapd
systemctl enable dnsmasq
systemctl enable avahi-daemon
CHEOF

# NOTE: USB gadget SSH (g_ether) is NOT enabled by default.
# The Pi Zero 2 W has one OTG port. Loading g_ether puts it in USB device
# mode, which prevents the Pi from enumerating FC devices plugged into it.
# FC detection (the primary function of this device) requires host mode.
#
# Network SSH also defaults off. For first-boot opt-in see docs/guide.html.
echo "[logfalcon] USB OTG stays in host mode for FC detection"
