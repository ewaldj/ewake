package core

import (
	"errors"
	"net/netip"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Entry is one parsed line of a MAC list.
type Entry struct {
	Line        int    `json:"line"`
	Raw         string `json:"raw"`
	MAC         string `json:"mac"`
	Address     string `json:"address"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Error       string `json:"error"`
	Existing    string `json:"existing"` // name of a stored host with this MAC
}

var (
	reLabel = regexp.MustCompile(`(?i)\b(mac[-_ ]?(address|adresse|addr)?|hwaddr|ether|lladdr|ip([-_ ]?(address|adresse))?|hostname|host|name|fqdn|dns)\s*[:=]\s*`)
	re0x    = regexp.MustCompile(`(?i)\b0x([0-9a-f]{12})\b`)

	// Order = priority. Variants with spaces come last because they are
	// most easily confused with normal text.
	macPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)[0-9a-f]{1,2}(:[0-9a-f]{1,2}){5}`),
		regexp.MustCompile(`(?i)[0-9a-f]{1,2}(-[0-9a-f]{1,2}){5}`),
		regexp.MustCompile(`(?i)[0-9a-f]{1,2}(\.[0-9a-f]{1,2}){5}`),
		regexp.MustCompile(`(?i)[0-9a-f]{1,2}(_[0-9a-f]{1,2}){5}`),
		regexp.MustCompile(`(?i)[0-9a-f]{4}([.:_-][0-9a-f]{4}){2}`),
		regexp.MustCompile(`(?i)[0-9a-f]{6}[.:_-][0-9a-f]{6}`),
		regexp.MustCompile(`(?i)[0-9a-f]{12}`),
		regexp.MustCompile(`(?i)[0-9a-f]{2}( +[0-9a-f]{2}){5}`),
		regexp.MustCompile(`(?i)[0-9a-f]{4}( +[0-9a-f]{4}){2}`),
		regexp.MustCompile(`(?i)[0-9a-f]{6} +[0-9a-f]{6}`),
	}
	reSep      = regexp.MustCompile(`[^0-9a-fA-F]+`)
	reHostname = regexp.MustCompile(`(?i)^([a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9])?\.)*[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9])?$`)
	reTLD      = regexp.MustCompile(`(?i)\.([a-z]{2,}|xn--[a-z0-9-]+)$`)
)

func isAlnum(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= utf8.RuneSelf
}
func isJoin(b byte) bool { return strings.IndexByte(":.-_", b) >= 0 }

// standsAlone: the match must not be part of a longer word
// (IPv6 address, host name like srv-00-11-22-33-44-55.local, ...).
func standsAlone(s string, a, b int) bool {
	if a > 0 && (isAlnum(s[a-1]) || isJoin(s[a-1]) && (a == 1 || isAlnum(s[a-2]) || isJoin(s[a-2]))) {
		return false
	}
	if b < len(s) && (isAlnum(s[b]) || isJoin(s[b]) && b+1 < len(s) && (isAlnum(s[b+1]) || isJoin(s[b+1]))) {
		return false
	}
	return true
}

func findMAC(s string) (mac string, a, b int) {
	for _, re := range macPatterns {
		for off := 0; off < len(s); {
			m := re.FindStringIndex(s[off:])
			if m == nil {
				break
			}
			a, b = off+m[0], off+m[1]
			if standsAlone(s, a, b) {
				return canonicalMAC(s[a:b]), a, b
			}
			off = a + 1
		}
	}
	return "", 0, 0
}

func canonicalMAC(m string) string {
	parts := reSep.Split(m, -1)
	if len(parts) == 6 {
		for i, p := range parts {
			if len(p) == 1 {
				parts[i] = "0" + p
			}
		}
	}
	h := strings.ToUpper(strings.Join(parts, ""))
	out := make([]string, 6)
	for i := range out {
		out[i] = h[i*2 : i*2+2]
	}
	return strings.Join(out, ":")
}

func checkMAC(m string) error {
	if m == "00:00:00:00:00:00" || m == "FF:FF:FF:FF:FF:FF" {
		return errors.New("This MAC address does not belong to a device")
	}
	return nil
}

func validHostname(s string) bool {
	s = strings.TrimSuffix(s, ".")
	return s != "" && len(s) <= 253 && reHostname.MatchString(s)
}

func isFQDN(s string) bool {
	s = strings.TrimSuffix(s, ".")
	return validHostname(s) && reTLD.MatchString(s)
}

func parseIP(s string) (string, bool) {
	s = strings.Trim(s, "[]()")
	if p, err := netip.ParsePrefix(s); err == nil {
		return p.Addr().String(), true
	}
	if a, err := netip.ParseAddr(s); err == nil {
		return a.String(), true
	}
	return "", false
}

// ParseLine parses one line. ok=false: empty line or comment.
func ParseLine(raw string) (e Entry, ok bool) {
	raw = strings.TrimSpace(strings.TrimPrefix(raw, "\ufeff"))
	e.Raw = raw
	s, comment, _ := strings.Cut(raw, "#")
	if strings.TrimSpace(s) == "" || strings.HasPrefix(s, "//") {
		return e, false
	}
	s = strings.NewReplacer(`"`, " ", "'", " ", "\u00a0", " ").Replace(s)
	s = re0x.ReplaceAllString(reLabel.ReplaceAllString(s, " "), "$1")

	mac, a, b := findMAC(s)
	if mac == "" {
		e.Error = "No MAC address found"
		return e, true
	}
	e.MAC = mac
	s = s[:a] + " " + s[b:]
	if err := checkMAC(mac); err != nil {
		e.Error = err.Error()
		return e, true
	}
	if other, _, _ := findMAC(s); other != "" {
		e.Error = "More than one MAC address in a line"
		return e, true
	}

	delimited := strings.ContainsAny(s, ";,|\t")
	fields := strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune(";,|\t", r) })
	var ip, fqdn string
	var texts []string
	for _, f := range fields {
		var words []string
		for _, w := range strings.Fields(f) {
			if v, isIP := parseIP(w); isIP && ip == "" {
				ip = v
			} else if !isIP && isFQDN(w) && fqdn == "" {
				fqdn = strings.TrimSuffix(w, ".")
			} else if strings.Trim(w, "-:=.") != "" {
				words = append(words, w)
			}
		}
		if len(words) > 0 {
			texts = append(texts, strings.Join(words, " "))
		}
	}
	if !delimited && len(texts) == 1 {
		texts = strings.SplitN(texts[0], " ", 2)
	}
	e.Address = ip
	if ip == "" {
		e.Address = fqdn
	} else if fqdn != "" && len(texts) == 0 {
		e.Name = fqdn
	} else if fqdn != "" {
		texts = append(texts, fqdn)
	}
	if e.Name == "" && len(texts) > 0 {
		e.Name, texts = texts[0], texts[1:]
	}
	if c := strings.TrimSpace(comment); c != "" {
		texts = append(texts, c)
	}
	e.Description = strings.Join(texts, ", ")
	return e, true
}

func ParseText(text string) []Entry {
	out := []Entry{}
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text)
	for i, l := range strings.Split(text, "\n") {
		if e, ok := ParseLine(l); ok {
			e.Line = i + 1
			out = append(out, e)
		}
	}
	return out
}
