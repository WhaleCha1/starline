package profile

import (
	"strconv"
	"strings"
	"time"
)

// Userinfo holds parsed quota and expiration values from a Subscription-Userinfo header.
type Userinfo struct {
	UploadBytes   int64     `json:"upload_bytes"`
	DownloadBytes int64     `json:"download_bytes"`
	TotalBytes    int64     `json:"total_bytes"`
	ExpireAt      time.Time `json:"expire_at,omitempty"`
	Raw           string    `json:"raw,omitempty"`
}

// ParseUserinfo parses a Clash/Mihomo Subscription-Userinfo header of the form:
// "upload=123; download=456; total=1024; expire=1735689600".
// Malformed fields are ignored gracefully without failing.
func ParseUserinfo(header string) Userinfo {
	var ui Userinfo
	header = strings.TrimSpace(header)
	if header == "" {
		return ui
	}
	ui.Raw = header
	for _, part := range strings.Split(header, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			continue
		}
		switch k {
		case "upload":
			ui.UploadBytes = n
		case "download":
			ui.DownloadBytes = n
		case "total":
			ui.TotalBytes = n
		case "expire":
			if n > 0 {
				ui.ExpireAt = time.Unix(n, 0).UTC()
			}
		}
	}
	return ui
}
