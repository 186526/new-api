package systemone

import "strings"

// ContentCodings splits Content-Encoding field values into the coding names they
// carry: lower-cased, trimmed, empty entries dropped. RFC 9110 makes the coding
// token case-insensitive and lets one field carry a list, so a caller reads
// "X-GZip" and "gzip" as the same coding.
func ContentCodings(values []string) []string {
	joined := strings.Join(values, ",")
	if joined == "" {
		return nil
	}
	codings := make([]string, 0, strings.Count(joined, ",")+1)
	for _, part := range strings.Split(joined, ",") {
		coding := strings.ToLower(strings.TrimSpace(part))
		if coding == "" {
			continue
		}
		codings = append(codings, coding)
	}
	return codings
}

// CanonicalCoding folds the spellings one coding is written in onto one name.
// x-gzip is the deprecated spelling of gzip, which the upstream accepts as the
// same coding, so the relay decodes it with the same reader.
func CanonicalCoding(coding string) string {
	switch coding {
	case "x-gzip":
		return "gzip"
	default:
		return coding
	}
}
