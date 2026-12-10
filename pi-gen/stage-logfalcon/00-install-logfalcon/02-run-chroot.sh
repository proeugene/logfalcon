#!/bin/bash -e
# Configure Wi-Fi hotspot

HOTSPOT_IP="192.168.4.1"

# Configure the AP even before carrier appears; retain its address on Wi-Fi restart.
systemctl mask dhcpcd.service 2>/dev/null || true
mkdir -p /etc/systemd/network
cat > /etc/systemd/network/10-wlan0-static.network <<'NETEOF'
[Match]
Name=wlan0

[Network]
Address=192.168.4.1/24
ConfigureWithoutCarrier=yes
IgnoreCarrierLoss=yes
DHCP=no
IPv6AcceptRA=no
NETEOF
systemctl enable systemd-networkd

# hostapd config (defaults — overridden by config-apply from logfalcon-config.txt)
if [[ ! -f /etc/logfalcon/hostapd.conf ]]; then
cat > /etc/logfalcon/hostapd.conf <<EOF
interface=wlan0
driver=nl80211
ssid=LogFalcon
wpa_passphrase=fpvpilot
hw_mode=g
channel=6
ieee80211n=1
wmm_enabled=1
auth_algs=1
wpa=2
wpa_key_mgmt=WPA-PSK
rsn_pairwise=CCMP
beacon_int=100
dtim_period=2
max_num_sta=8
country_code=GB
ieee80211d=1
EOF
fi

# Allow bbsyncer (web server) to rewrite hostapd.conf for settings save
chown bbsyncer:bbsyncer /etc/logfalcon/hostapd.conf
chmod 600 /etc/logfalcon/hostapd.conf
ln -sfn ../logfalcon/hostapd.conf /etc/hostapd/hostapd.conf

# Enable hostapd config
sed -i 's|#DAEMON_CONF=.*|DAEMON_CONF="/etc/hostapd/hostapd.conf"|' /etc/default/hostapd 2>/dev/null || true

# Belt-and-suspenders: tell NetworkManager to never manage wlan0 or usb0,
# in case NM gets un-masked by a later package install or user action.
mkdir -p /etc/NetworkManager/conf.d
cat > /etc/NetworkManager/conf.d/logfalcon-unmanaged.conf <<EOF
[keyfile]
unmanaged-devices=interface-name:wlan0
EOF

# dnsmasq config
cat > /etc/dnsmasq.d/logfalcon.conf <<EOF
interface=wlan0
# Follow the AP address as networkd adds it, including after a restart.
bind-dynamic
dhcp-range=192.168.4.2,192.168.4.20,24h
dhcp-option=option:router,${HOTSPOT_IP}
log-dhcp
# Explicit alias — http://log.falcon opens the dashboard from any browser
address=/log.falcon/${HOTSPOT_IP}
# Wildcard catch-all — any other URL also resolves to the Pi
address=/#/${HOTSPOT_IP}
EOF

grep -q "^no-resolv" /etc/dnsmasq.conf 2>/dev/null || echo "no-resolv" >> /etc/dnsmasq.conf

# Keep the radio and networkd ordering. Their startup alone does not
# guarantee that the static address is already assigned.
mkdir -p /etc/systemd/system/dnsmasq.service.d
cat > /etc/systemd/system/dnsmasq.service.d/wait-for-wlan0.conf <<EOF
[Unit]
After=sys-subsystem-net-devices-wlan0.device systemd-networkd.service logfalcon-wifi-init.service
Requires=sys-subsystem-net-devices-wlan0.device systemd-networkd.service logfalcon-wifi-init.service
[Service]
Restart=on-failure
RestartSec=3
EOF

dnsmasq --test

# hostapd override: also ensure it starts after wlan0 device is ready.
mkdir -p /etc/systemd/system/hostapd.service.d
cat > /etc/systemd/system/hostapd.service.d/wait-for-wlan0.conf <<EOF
[Unit]
After=sys-subsystem-net-devices-wlan0.device logfalcon-wifi-init.service
Requires=sys-subsystem-net-devices-wlan0.device systemd-networkd.service logfalcon-wifi-init.service
[Service]
Restart=on-failure
RestartSec=3
EOF

# avahi mDNS hostname
sed -i 's/^#*host-name=.*/host-name=logfalcon/' /etc/avahi/avahi-daemon.conf 2>/dev/null || true

# ── Wi-Fi regulatory domain + rfkill ─────────────────────────────────────────
# The Linux wireless subsystem (cfg80211) must have a country code set before
# hostapd can start AP mode. Without it the chip stays in world regulatory
# mode (00) which blocks or restricts AP mode — especially on Pi Zero 2 W.
#
# wpa_supplicant normally sets the country, but we disable it.
# Fix: a oneshot systemd service that runs iw/rfkill before hostapd.
#
# Also write a minimal wpa_supplicant.conf with country= so cfg80211 picks it
# up from the file even with wpa_supplicant disabled.
mkdir -p /etc/wpa_supplicant
cat > /etc/wpa_supplicant/wpa_supplicant.conf <<EOF
country=GB
ctrl_interface=DIR=/var/run/wpa_supplicant GROUP=netdev
update_config=1
EOF

# crda fallback
if [ -f /etc/default/crda ]; then
    sed -i 's/^REGDOMAIN=.*/REGDOMAIN=GB/' /etc/default/crda
    grep -q "^REGDOMAIN=" /etc/default/crda || echo "REGDOMAIN=GB" >> /etc/default/crda
fi

systemctl enable logfalcon-wifi-init.service
