package devices

import (
	"errors"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	cgnat       = netip.MustParsePrefix("100.64.0.0/10")
	ecsMetadata = netip.MustParseAddr("100.100.100.200")
	ec2Services = netip.MustParsePrefix("fd00:ec2::/32")
	label       = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	// Reject abbreviated IPv4 forms and legacy octal/hex numeric hosts.
	numeric = regexp.MustCompile(`^([0-9]+|0x[0-9a-f]+)(\.([0-9]+|0x[0-9a-f]+))*$`)
	errURL  = errors.New("请填写内网控制器的 HTTP 或 HTTPS 地址，不含账号、查询参数或额外路径")
)

// AllowedAddr must also be checked on the actual destination IP at dial time.
// Cloud metadata endpoints inside the otherwise permitted ranges are excluded.
func AllowedAddr(a netip.Addr) bool {
	if !a.IsValid() || a.Zone() != "" {
		return false
	}
	a = a.Unmap()
	return (a.IsPrivate() || cgnat.Contains(a)) && a != ecsMetadata && !ec2Services.Contains(a)
}

func validHost(host string) bool {
	host = strings.TrimSuffix(host, ".")
	if host == "" || len(host) > 253 || numeric.MatchString(host) ||
		host == "localhost" || strings.HasSuffix(host, ".localhost") || host == "metadata.google.internal" {
		return false
	}
	for _, part := range strings.Split(host, ".") {
		if !label.MatchString(part) {
			return false
		}
	}
	return true
}

func origin(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if len(raw) > 512 || strings.ContainsAny(raw, "?#%\\") {
		return "", errURL
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Host == "" || strings.HasSuffix(u.Host, ":") ||
		(u.Scheme != "http" && u.Scheme != "https") {
		return "", errURL
	}
	switch u.Path {
	case "", "/", "/ui", "/ui/":
	default:
		return "", errURL
	}
	host := strings.ToLower(u.Hostname())
	bracketed := strings.HasPrefix(u.Host, "[")
	if addr, err := netip.ParseAddr(host); err == nil {
		if !AllowedAddr(addr) || addr.Is6() != bracketed {
			return "", errURL
		}
		host = addr.String()
		if addr.Is6() {
			host = "[" + host + "]"
		}
	} else if bracketed || !validHost(host) {
		return "", errURL
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return "", errURL
		}
		if !(n == 80 && u.Scheme == "http" || n == 443 && u.Scheme == "https") {
			host += ":" + strconv.FormatUint(n, 10)
		}
	}
	return u.Scheme + "://" + host, nil
}

func cleanText(s string) bool {
	return utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}

func prepare(prev Device, in Input) (Device, error) {
	d := Device{
		ID: prev.ID, Name: strings.TrimSpace(in.Name), Kind: in.Kind,
		Group: strings.TrimSpace(in.Group), Secret: prev.Secret,
	}
	if d.Name == "" || !cleanText(d.Name) || utf8.RuneCountInString(d.Name) > 80 {
		return Device{}, errors.New("设备名称应为 1 到 80 个字符")
	}
	if !cleanText(d.Group) || utf8.RuneCountInString(d.Group) > 64 {
		return Device{}, errors.New("分组名称最多 64 个字符")
	}
	switch d.Kind {
	case "nikki", "mihomo", "openclash":
	default:
		return Device{}, errors.New("请选择 Nikki、Mihomo 或 OpenClash")
	}
	var err error
	if d.URL, err = origin(in.URL); err != nil {
		return Device{}, err
	}
	if in.Secret != nil {
		d.Secret = *in.Secret
	} else if prev.Secret != "" && prev.URL != d.URL {
		return Device{}, errors.New("地址已更改，请重新输入新设备的密钥或明确清除密钥")
	}
	if len(d.Secret) > 4096 || strings.TrimSpace(d.Secret) != d.Secret || !cleanText(d.Secret) {
		return Device{}, errors.New("密钥不能包含控制字符或首尾空白，长度上限为 4096 字节")
	}
	d.HasSecret = d.Secret != ""
	return d, nil
}
