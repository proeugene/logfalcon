package web

import (
	"net"
	"net/netip"
	"strconv"
	"strings"
)

func allowDashboardHost(authority, hostname string) bool {
	host := authority
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		// A bracketed IPv6 address can omit the port.
		ip, err := netip.ParseAddr(host[1 : len(host)-1])
		return err == nil && ip.Is6()
	}
	if strings.Contains(host, ":") {
		var port string
		var err error
		host, port, err = net.SplitHostPort(host)
		if err != nil {
			return false
		}
		value, err := strconv.ParseUint(port, 10, 16)
		if err != nil || value == 0 {
			return false
		}
		if strings.HasPrefix(authority, "[") {
			ip, err := netip.ParseAddr(host)
			return err == nil && ip.Is6()
		}
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	switch host {
	case "localhost", "log.falcon", "logfalcon", "logfalcon.local":
		return true
	}
	return hostname != "" && (host == hostname || (!strings.Contains(hostname, ".") && host == hostname+".local"))
}
