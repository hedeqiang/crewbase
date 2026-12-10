package datasources

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// DetectPIIMode infers a sensible default masking policy from a column name.
func DetectPIIMode(colName string) MaskMode {
	c := strings.ToLower(strings.TrimSpace(colName))
	if dot := strings.LastIndex(c, "."); dot >= 0 {
		c = c[dot+1:]
	}
	switch {
	case c == "token" || strings.HasSuffix(c, "_token") || containsAny(c, "password", "passwd", "pwd_hash", "secret", "private_key", "privatekey", "access_key", "api_key", "apikey", "auth_token", "api_token", "access_token", "refresh_token", "session_token", "bearer_token", "security_token"):
		return MaskRedact
	case containsAny(c, "phone", "mobile", "cellphone", "tel_no", "telephone", "email", "e_mail", "id_card", "idcard", "id_number", "identity_no", "ssn", "social_security", "tax_id", "passport", "bank_card", "bank_account", "card_no", "credit_card", "iban", "salary", "wage"):
		return MaskPartial
	default:
		return MaskNone
	}
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// ResolveMaskMode picks the effective masking mode for a column:
// explicit "table.col" rule > explicit "col" rule > auto-detected PII (if AutoMaskPII enabled).
func ResolveMaskMode(cfg DataSourceConfig, table, col string) MaskMode {
	colLow := strings.ToLower(strings.TrimSpace(col))
	tblLow := strings.ToLower(strings.TrimSpace(table))
	if len(cfg.MaskRules) > 0 {
		if tblLow != "" {
			if m, ok := cfg.MaskRules[tblLow+"."+colLow]; ok {
				return m
			}
			// Also match short table name without schema prefix
			if dot := strings.LastIndex(tblLow, "."); dot >= 0 {
				if m, ok := cfg.MaskRules[tblLow[dot+1:]+"."+colLow]; ok {
					return m
				}
			}
		}
		if m, ok := cfg.MaskRules[colLow]; ok {
			return m
		}
		// Match suffix column name (e.g. ES "user.phone" -> "phone")
		if dot := strings.LastIndex(colLow, "."); dot >= 0 {
			if m, ok := cfg.MaskRules[colLow[dot+1:]]; ok {
				return m
			}
		}
	}
	if cfg.AutoMaskPII {
		return DetectPIIMode(colLow)
	}
	return MaskNone
}

// ApplyMask transforms a single cell value before returning it to the LLM or UI.
func ApplyMask(mode MaskMode, salt string, val any) any {
	if mode == MaskNone || val == nil {
		return val
	}
	s := fmt.Sprint(val)
	if s == "" {
		return ""
	}
	switch mode {
	case MaskRedact:
		return "[REDACTED]"
	case MaskHash:
		sum := sha256.Sum256([]byte(salt + ":" + s))
		return "h_" + hex.EncodeToString(sum[:4])
	case MaskPartial:
		return partialMask(s)
	default:
		return val
	}
}

func partialMask(s string) string {
	// Email: keep first char + domain
	if at := strings.IndexByte(s, '@'); at > 0 && at < len(s)-1 {
		local := []rune(s[:at])
		domain := s[at:]
		if len(local) <= 1 {
			return "*" + domain
		}
		return string(local[:1]) + "***" + domain
	}
	r := []rune(s)
	n := len(r)
	switch {
	case n <= 2:
		return strings.Repeat("*", n)
	case n <= 6:
		return string(r[:1]) + strings.Repeat("*", n-2) + string(r[n-1:])
	case n == 11 && isAllDigits(r):
		// Chinese / standard 11-digit mobile number: 138****5678
		return string(r[:3]) + "****" + string(r[7:])
	default:
		return string(r[:3]) + "****" + string(r[n-3:])
	}
}

func isAllDigits(r []rune) bool {
	for _, ch := range r {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	return true
}

// ApplyRowMasking masks any matching columns in-place across a QueryResult.
func ApplyRowMasking(cfg DataSourceConfig, tables []string, res *QueryResult) {
	if res == nil || len(res.Columns) == 0 {
		return
	}
	salt := cfg.ID
	var maskedCols []string
	colModes := make([]MaskMode, len(res.Columns))
	for i := range res.Columns {
		col := res.Columns[i].Name
		mode := MaskNone
		for _, tbl := range tables {
			if m := ResolveMaskMode(cfg, tbl, col); m != MaskNone {
				mode = m
				break
			}
		}
		if mode == MaskNone {
			mode = ResolveMaskMode(cfg, "", col)
		}
		// Never mask pure numeric aggregate aliases like count(*), sum(...), avg(...)
		low := strings.ToLower(col)
		if strings.HasPrefix(low, "count") || strings.HasPrefix(low, "sum(") || strings.HasPrefix(low, "avg(") {
			mode = MaskNone
		}
		colModes[i] = mode
		if mode != MaskNone {
			res.Columns[i].Masked = mode
			maskedCols = append(maskedCols, col)
		}
	}
	if len(maskedCols) == 0 {
		return
	}
	for r := range res.Rows {
		row := res.Rows[r]
		for c, mode := range colModes {
			if mode != MaskNone && c < len(row) {
				row[c] = ApplyMask(mode, salt, row[c])
			}
		}
	}
	res.MaskedColumns = maskedCols
}
