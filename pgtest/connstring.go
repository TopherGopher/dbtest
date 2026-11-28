package pgtest

import (
	"net/url"
	"strings"
)

// withDatabase returns a connection string that is connString with its
// database changed to name. It reads either form as pgx and libpq do.
func withDatabase(connString, name string) string {
	if isURL(connString) {
		return urlWithDatabase(connString, name)
	}
	// In the keyword/value form, the last value given for a keyword wins.
	return endKeywordValue(connString) + " dbname=" + quoteValue(name)
}

// isURL reports whether pgx reads a connection string as a URL.
func isURL(s string) bool {
	return strings.HasPrefix(s, "postgres://") || strings.HasPrefix(s, "postgresql://")
}

// urlWithDatabase replaces a URL's path with name, and drops any query
// parameter that would name another database in its place.
func urlWithDatabase(u, name string) string {
	end := hostsEnd(u)
	_, query, _ := strings.Cut(u[end:], "?")
	changed := u[:end] + "/" + url.PathEscape(name)
	if query = withoutDatabaseParams(query); query != "" {
		changed += "?" + query
	}
	return changed
}

// hostsEnd returns where a URL's user, hosts and ports end, and so where
// its path or query starts. It follows pgx: the user ends at the first @
// before any /, and a bracketed IPv6 address may hold a / or a ?.
func hostsEnd(u string) int {
	i := strings.Index(u, "://") + len("://")
	if at := strings.IndexAny(u[i:], "@/"); at >= 0 && u[i+at] == '@' {
		i += at + 1
	}
	for {
		if strings.HasPrefix(u[i:], "[") {
			i += max(strings.IndexByte(u[i:], ']'), 0)
		}
		next := strings.IndexAny(u[i:], "/?,")
		if next < 0 {
			return len(u)
		}
		i += next
		if u[i] != ',' {
			return i
		}
		i++
	}
}

// withoutDatabaseParams drops the parameters a URL's query names its
// database with. pgx reads both dbname and database, and either overrides
// the path.
func withoutDatabaseParams(query string) string {
	var kept []string
	for _, param := range strings.Split(query, "&") {
		if !namesDatabase(param) {
			kept = append(kept, param)
		}
	}
	return strings.Join(kept, "&")
}

// namesDatabase reports whether a query parameter is dbname or database.
// pgx trims spaces from a key and decodes it before it reads it.
func namesDatabase(param string) bool {
	key, _, _ := strings.Cut(param, "=")
	key, err := url.PathUnescape(strings.Trim(key, " "))
	return err == nil && (key == "dbname" || key == "database")
}

// spaces are the characters that separate keyword/value pairs.
const spaces = " \t\n\r\v\f"

// endKeywordValue returns s ready to have a pair appended. As s is read, an
// appended pair would otherwise become part of its last value: when that
// value is empty, as in "host=", or ends in a backslash, which escapes the
// end of the string.
func endKeywordValue(s string) string {
	empty, dangling := lastValue(s)
	if dangling {
		s = s[:len(s)-1]
	}
	if empty {
		s += "''"
	}
	return s
}

// lastValue reports whether the last value in s is unquoted and empty once
// any dangling backslash is dropped, and whether it ends in one.
func lastValue(s string) (empty, dangling bool) {
	for {
		eq := strings.IndexByte(s, '=')
		if eq < 0 {
			return empty, dangling
		}
		s = strings.TrimLeft(s[eq+1:], spaces)
		if strings.HasPrefix(s, "'") {
			s = s[quotedLen(s):]
			empty, dangling = false, false
			continue
		}
		var n int
		n, dangling = unquotedLen(s)
		s = s[n:]
		if dangling {
			n--
		}
		empty = n == 0
	}
}

// quotedLen returns the length of the quoted value s starts with, closing
// quote included. A backslash escapes the character after it.
func quotedLen(s string) int {
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '\'':
			return i + 1
		}
	}
	return len(s)
}

// unquotedLen returns the length of the unquoted value s starts with, and
// whether it ends in a backslash with nothing after it to escape.
func unquotedLen(s string) (n int, dangling bool) {
	for n < len(s) && !strings.ContainsRune(spaces, rune(s[n])) {
		if s[n] == '\\' {
			n++
			if n == len(s) {
				return n, true
			}
		}
		n++
	}
	return n, false
}

// quoteValue quotes a keyword/value value, so that it may hold spaces,
// quotes and backslashes.
func quoteValue(v string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(v) + "'"
}
