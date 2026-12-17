package datasources

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// DetectPIIMode infers a sensible default masking policy from a column name.
func DetectPIIMode(colName string) MaskMode {
	c := strings.ToLower(strings.TrimSpace(colName))
	if dot := strings.LastIndex(c, "."); dot >= 0 {
		c = c[dot+1:]
	}
	// Chinese headers, as a CSV exported from a spreadsheet or a column
	// comment-turned-name carries them (手机号, 身份证号, 登录密码).
	switch {
	case containsAny(c, "密码", "口令", "密钥"):
		return MaskRedact
	case containsAny(c, "手机", "电话", "邮箱", "电子邮件", "身份证", "证件号", "护照", "银行卡", "银行账", "卡号"):
		return MaskPartial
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

// Resolve the policy once per possible source, taking the strictest result
// when ownership is ambiguous. ResolveMaskMode already falls back to the
// column-wide rule and auto-detection. Applying either again here would
// override an explicit table rule such as assets.token = none.
func nameMaskMode(cfg DataSourceConfig, tables []string, col string) MaskMode {
	if len(tables) == 0 {
		return ResolveMaskMode(cfg, "", col)
	}
	mode := MaskNone
	for _, tbl := range tables {
		mode = maxMode(mode, ResolveMaskMode(cfg, tbl, col))
	}
	return mode
}

// Schema snapshots outlive rule changes and are shared with readers.
// Recompute derived masks without changing a previously returned snapshot
// or keeping enum samples visible after a column becomes protected.
func schemaWithMasks(cfg DataSourceConfig, snap *SchemaSnapshot) *SchemaSnapshot {
	out := snap
	for i, table := range snap.Tables {
		copied := false
		for j, col := range table.Columns {
			mode := ResolveMaskMode(cfg, table.Name, col.Name)
			if mode == col.AutoMask && (mode == MaskNone || len(col.Samples) == 0) {
				continue
			}
			if out == snap {
				clone := *snap
				clone.Tables = slices.Clone(snap.Tables)
				out = &clone
			}
			if !copied {
				out.Tables[i].Columns = slices.Clone(table.Columns)
				copied = true
			}
			col.AutoMask = mode
			if mode != MaskNone {
				col.Samples = nil
			}
			out.Tables[i].Columns[j] = col
		}
	}
	return out
}

// isAggregateColumnName matches default output names of cardinality aggregates such as
// "count", "count(*)" or ClickHouse "uniqExact(user_id)". A name that merely starts with
// "count" (country_phone, count_phone) is NOT exempt.
func isAggregateColumnName(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	if low == "count" {
		return true
	}
	open := strings.IndexByte(low, '(')
	if open <= 0 || !strings.HasSuffix(low, ")") || !countFuncs[strings.ToUpper(low[:open])] {
		return false
	}
	depth := 0
	for i := open; i < len(low); i++ {
		switch low[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 && i != len(low)-1 {
				return false // e.g. "count(x) || (phone)"
			}
		}
	}
	return depth == 0
}

var (
	piiEmailValue  = regexp.MustCompile(`^[A-Za-z0-9._%+\-]+@[A-Za-z0-9\-]+(\.[A-Za-z0-9\-]+)*\.[A-Za-z]{2,}$`)
	piiMobileValue = regexp.MustCompile(`^(\+?86[ -]?)?1[3-9][0-9]{9}$`)
	piiIDCardValue = regexp.MustCompile(`^[1-9][0-9]{16}[0-9Xx]$`)
)

// looksLikePIIValue detects values that are themselves an e-mail address, a mobile
// number or a mainland-China ID card number, regardless of the column name.
func looksLikePIIValue(s string) bool {
	s = strings.TrimSpace(s)
	if len(s) < 6 || len(s) > 254 {
		return false
	}
	return piiEmailValue.MatchString(s) || piiMobileValue.MatchString(s) || piiIDCardValue.MatchString(s)
}

// applyColumnModes masks cells in place. Columns without a mode are scanned for
// PII-looking string values when AutoMaskPII is enabled (exempt aggregates skipped).
func applyColumnModes(cfg DataSourceConfig, res *QueryResult, modes []MaskMode, exempt []bool) {
	salt := cfg.ID
	var maskedCols []string
	for c := range res.Columns {
		mode := MaskNone
		if c < len(modes) {
			mode = maxMode(MaskNone, modes[c])
		}
		if mode != MaskNone {
			res.Columns[c].Masked = mode
			maskedCols = append(maskedCols, res.Columns[c].Name)
			for _, row := range res.Rows {
				if c < len(row) {
					row[c] = ApplyMask(mode, salt, row[c])
				}
			}
			continue
		}
		if !cfg.AutoMaskPII || (c < len(exempt) && exempt[c]) {
			continue
		}
		hit := false
		for _, row := range res.Rows {
			if c >= len(row) {
				continue
			}
			if s, ok := row[c].(string); ok && looksLikePIIValue(s) {
				row[c] = ApplyMask(MaskPartial, salt, s)
				hit = true
			}
		}
		if hit {
			res.Columns[c].Masked = MaskPartial
			maskedCols = append(maskedCols, res.Columns[c].Name)
		}
	}
	if len(maskedCols) > 0 {
		res.MaskedColumns = maskedCols
	}
}

// ApplyRowMasking masks result columns by output column name (Elasticsearch, SLS and
// other non-SQL engines). SQL engines use ApplySQLRowMasking, which also follows
// aliases and expressions back to their source columns.
func ApplyRowMasking(cfg DataSourceConfig, tables []string, res *QueryResult) {
	if res == nil || len(res.Columns) == 0 || !maskingEnabled(cfg) {
		return
	}
	modes := make([]MaskMode, len(res.Columns))
	exempt := make([]bool, len(res.Columns))
	for i, c := range res.Columns {
		if isAggregateColumnName(c.Name) {
			exempt[i] = true
			continue
		}
		modes[i] = nameMaskMode(cfg, tables, c.Name)
	}
	applyColumnModes(cfg, res, modes, exempt)
}
