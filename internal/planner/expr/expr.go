// Package expr parses the bounded Ossie metric expression grammar:
//
//	MetricExpr := Term ( '/' Denom )?
//	Denom      := Term | 'NULLIF' '(' Term ',' Number ')'
//	Term       := AggFunc '(' [ 'DISTINCT' ] Scalar ')'
//	AggFunc    := SUM | COUNT | AVG | MIN | MAX
//
// Scalar is a SQL scalar expression whose column references are written as
// dataset.field. Anything outside this grammar is rejected at validation
// time, never at query time.
package expr

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// FieldRef is a dataset.field reference inside a scalar expression.
type FieldRef struct {
	Dataset string `json:"dataset"`
	Field   string `json:"field"`
}

func (r FieldRef) String() string { return r.Dataset + "." + r.Field }

// AggTerm is one aggregation over a scalar expression.
type AggTerm struct {
	Func     string     `json:"func"` // SUM, COUNT, AVG, MIN, MAX
	Distinct bool       `json:"distinct,omitempty"`
	Scalar   string     `json:"scalar"` // raw scalar with dataset.field refs
	Refs     []FieldRef `json:"refs"`
}

// MetricExpr is a parsed metric: an aggregation or a ratio of two.
type MetricExpr struct {
	Numerator   AggTerm  `json:"numerator"`
	Denominator *AggTerm `json:"denominator,omitempty"`
}

// Datasets returns the sorted, unique datasets referenced by the expression.
func (m MetricExpr) Datasets() []string {
	set := map[string]bool{}
	for _, r := range m.Numerator.Refs {
		set[r.Dataset] = true
	}
	if m.Denominator != nil {
		for _, r := range m.Denominator.Refs {
			set[r.Dataset] = true
		}
	}
	out := make([]string, 0, len(set))
	for d := range set {
		out = append(out, d)
	}
	sort.Strings(out)
	return out
}

var aggFuncs = map[string]bool{"SUM": true, "COUNT": true, "AVG": true, "MIN": true, "MAX": true}

type parser struct {
	in  string
	pos int
}

// Parse parses a metric expression string.
func Parse(s string) (MetricExpr, error) {
	p := &parser{in: s}
	num, err := p.parseTerm()
	if err != nil {
		return MetricExpr{}, err
	}
	p.skipSpace()
	if p.eof() {
		return MetricExpr{Numerator: num}, nil
	}
	if p.in[p.pos] != '/' {
		return MetricExpr{}, fmt.Errorf("metric expression %q: unexpected %q at offset %d, expected '/' or end", s, p.in[p.pos:], p.pos)
	}
	p.pos++
	den, err := p.parseDenom()
	if err != nil {
		return MetricExpr{}, err
	}
	p.skipSpace()
	if !p.eof() {
		return MetricExpr{}, fmt.Errorf("metric expression %q: trailing input %q", s, p.in[p.pos:])
	}
	return MetricExpr{Numerator: num, Denominator: &den}, nil
}

func (p *parser) parseDenom() (AggTerm, error) {
	p.skipSpace()
	save := p.pos
	ident := p.readIdent()
	if strings.EqualFold(ident, "NULLIF") {
		p.skipSpace()
		if !p.consume('(') {
			return AggTerm{}, fmt.Errorf("expected '(' after NULLIF at offset %d", p.pos)
		}
		t, err := p.parseTerm()
		if err != nil {
			return AggTerm{}, err
		}
		p.skipSpace()
		if !p.consume(',') {
			return AggTerm{}, fmt.Errorf("expected ',' in NULLIF at offset %d", p.pos)
		}
		p.skipSpace()
		p.readNumber()
		p.skipSpace()
		if !p.consume(')') {
			return AggTerm{}, fmt.Errorf("expected ')' closing NULLIF at offset %d", p.pos)
		}
		return t, nil
	}
	p.pos = save
	return p.parseTerm()
}

func (p *parser) parseTerm() (AggTerm, error) {
	p.skipSpace()
	fn := strings.ToUpper(p.readIdent())
	if !aggFuncs[fn] {
		return AggTerm{}, fmt.Errorf("expected aggregate function (SUM/COUNT/AVG/MIN/MAX) at offset %d, got %q", p.pos, fn)
	}
	p.skipSpace()
	if !p.consume('(') {
		return AggTerm{}, fmt.Errorf("expected '(' after %s at offset %d", fn, p.pos)
	}
	inner, err := p.readBalanced()
	if err != nil {
		return AggTerm{}, err
	}
	inner = strings.TrimSpace(inner)
	distinct := false
	if up := strings.ToUpper(inner); strings.HasPrefix(up, "DISTINCT") && len(inner) > 8 && unicode.IsSpace(rune(inner[8])) {
		distinct = true
		inner = strings.TrimSpace(inner[8:])
	}
	if inner == "" {
		return AggTerm{}, fmt.Errorf("%s(...) has empty argument", fn)
	}
	refs, err := ScanRefs(inner)
	if err != nil {
		return AggTerm{}, err
	}
	if len(refs) == 0 && inner != "*" {
		return AggTerm{}, fmt.Errorf("%s(%s): no dataset.field reference found; metric scalars must reference fields as dataset.field", fn, inner)
	}
	return AggTerm{Func: fn, Distinct: distinct, Scalar: inner, Refs: refs}, nil
}

// readBalanced reads up to the ')' matching the already-consumed '(',
// respecting nested parens and single-quoted strings.
func (p *parser) readBalanced() (string, error) {
	depth := 1
	start := p.pos
	for p.pos < len(p.in) {
		c := p.in[p.pos]
		switch c {
		case '\'':
			p.pos++
			for p.pos < len(p.in) && p.in[p.pos] != '\'' {
				p.pos++
			}
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				out := p.in[start:p.pos]
				p.pos++
				return out, nil
			}
		}
		p.pos++
	}
	return "", fmt.Errorf("unbalanced parentheses in %q", p.in)
}

func (p *parser) skipSpace() {
	for p.pos < len(p.in) && unicode.IsSpace(rune(p.in[p.pos])) {
		p.pos++
	}
}

func (p *parser) eof() bool { return p.pos >= len(p.in) }

func (p *parser) consume(c byte) bool {
	if p.pos < len(p.in) && p.in[p.pos] == c {
		p.pos++
		return true
	}
	return false
}

func (p *parser) readIdent() string {
	p.skipSpace()
	start := p.pos
	for p.pos < len(p.in) && (isIdentChar(p.in[p.pos])) {
		p.pos++
	}
	return p.in[start:p.pos]
}

func (p *parser) readNumber() string {
	start := p.pos
	for p.pos < len(p.in) && (p.in[p.pos] >= '0' && p.in[p.pos] <= '9' || p.in[p.pos] == '.' || p.in[p.pos] == '-') {
		p.pos++
	}
	return p.in[start:p.pos]
}

func isIdentChar(c byte) bool {
	return isIdentStart(c) || c >= '0' && c <= '9'
}

// sqlKeywords are identifiers never treated as column references when
// scanning or qualifying scalar expressions.
var sqlKeywords = map[string]bool{
	"AND": true, "OR": true, "NOT": true, "NULL": true, "CASE": true,
	"WHEN": true, "THEN": true, "ELSE": true, "END": true, "IN": true,
	"IS": true, "LIKE": true, "BETWEEN": true, "DISTINCT": true,
	"TRUE": true, "FALSE": true, "INTERVAL": true, "AS": true,
	"DIV": true, "MOD": true,
}

// Names in a scalar expression. Engines differ in the quotes they put around one.
const (
	bareName   = `[A-Za-z_[:^ascii:]][\w[:^ascii:]]*`
	quotedName = `(?:"(?:""|[^"])*"|` + "`(?:``|[^`])*`)"
	anyName    = `(?:` + bareName + `|` + quotedName + `)`
)

// infixOperators are operators only after a value. Trino allows them as column
// names, so they are not in sqlKeywords.
var infixOperators = map[string]bool{"XOR": true, "REGEXP": true, "RLIKE": true}

// niladicFunctions are called without parentheses. They are not in sqlKeywords,
// because in a row filter these names are columns.
var niladicFunctions = map[string]bool{
	"CURRENT_DATE": true, "CURRENT_TIME": true, "CURRENT_TIMESTAMP": true,
	"CURRENT_USER": true, "LOCALTIME": true, "LOCALTIMESTAMP": true,
}

// lexeme matches the next piece of a scalar expression. The first group is a value
// and the last one a word or a dotted name. The groups between them hold no column,
// because a word there belongs to the SQL around it, as in EXTRACT(YEAR FROM ts).
var lexeme = regexp.MustCompile(`(?is)(` +
	`(?:(\w+)\s*)?'(?:''|[^'])*'|` + // 'text', DATE '2024-01-01', X'1F'
	`(\d[\w.]*|` + quotedName + `(?:\.` + anyName + `)+)|` + // 1e3, "a"."b"
	`\.(` + anyName + `)|` + // a field of a row, as in items[1].price
	`"((?:""|[^"])*")|` + "`((?:``|[^`])*`)|" + // a quoted column
	`[)\]])|(` +
	`--[^\n]*\n|/\*.*?\*/|` +
	`AT\s+TIME\s+ZONE\b|ON\s+(?:EMPTY|ERROR)\b|ARRAY\s*\[|` +
	`(?:EXTRACT\s*\(\s*\w+|BOTH|LEADING|TRAILING|DISTINCT)\s+FROM\b|` +
	`TIMESTAMP(?:ADD|DIFF)\s*\(\s*\w+|INTERVAL\s+\d+\s+\w+\s*,\s*(?:FLOOR|CEIL)\b|` +
	`(?:PARTITION|ORDER)\s+BY\b|OVER\s*\(\s*(?:ROWS|RANGE)\b|UNBOUNDED\s+\w+|CURRENT\s+ROW\b)|` +
	`(` + bareName + `(?:\.` + bareName + `)?)|\S`)

// lambda matches where a parameter of a lambda is declared, x -> or x, y) ->. A path
// in quotes follows the arrow that reads JSON.
var lambda = regexp.MustCompile(`^` + bareName + `(?:[^()]*\))?\s*->\s*[^\s'"]`)

// starrocksText matches the string literals of StarRocks, and the comments and
// quoted names in which a quote does not open one.
var starrocksText = regexp.MustCompile("(?s)--[^\n]*|/\\*.*?\\*/|`[^`]*`|" + `'(?:\\.|''|[^'\\])*'|"(?:\\.|""|[^"\\])*"`)

// StandardStrings writes the string literals of a StarRocks expression in single
// quotes, with a quote inside doubled. Other backslash escapes stay as they are.
func StandardStrings(sql string) string {
	return starrocksText.ReplaceAllStringFunc(sql, func(s string) string {
		q := s[:1]
		if q != "'" && q != `"` {
			return s
		}
		s = strings.NewReplacer(`\\`, `\\`, `\'`, `'`, `\"`, `"`, q+q, q).Replace(s[1 : len(s)-1])
		return "'" + strings.ReplaceAll(s, "'", "''") + "'"
	})
}

// mask overwrites, byte for byte, the words of a scalar expression that are neither
// a column nor recognized on their own like keywords, functions and string literals.
func mask(scalar string) string {
	out, params := []byte(scalar), map[string]bool{}
	blank := func(from, to int) {
		for i := from; i < to; i++ {
			out[i] = '#'
		}
	}
	value := false // a word that follows a value is an operator or a unit
	for _, m := range lexeme.FindAllStringSubmatchIndex(scalar, -1) {
		word := len(m) - 2
		for g := 4; g < word; g += 2 {
			blank(m[g], m[g+1])
		}
		if m[word] < 0 {
			value = m[2] >= 0
			continue
		}
		from, to := m[word], m[word+1]
		text := strings.ToUpper(scalar[from:to])
		head, _, dotted := strings.Cut(text, ".")
		params[text] = params[text] || lambda.MatchString(scalar[from:])
		operator := value && infixOperators[text]
		if params[head] || niladicFunctions[text] || value && !dotted {
			blank(from, to)
		}
		if text != "NOT" { // a NOT RLIKE b: the word after NOT still follows a
			value = text == "END" || !operator && !sqlKeywords[text] && text != "FROM" && text != "FOR"
		}
		if text == "AS" { // CAST(x AS type): the type ends at the closing parenthesis
			typ, _ := (&parser{in: scalar, pos: to}).readBalanced()
			blank(to, to+len(typ))
		}
	}
	return string(out)
}

// ScanRefs extracts dataset.field references from a scalar expression.
// Bare identifiers that are not followed by '(' (function calls) and not
// keywords are rejected: inside metric expressions every column must be
// dataset-qualified so the planner can resolve the join graph.
func ScanRefs(scalar string) ([]FieldRef, error) {
	var refs []FieldRef
	seen := map[string]bool{}
	// A name in quotes is a bare identifier too, so it has to be seen as one.
	orig, scalar := scalar, mask(strings.NewReplacer(`"`, " ", "`", " ").Replace(scalar))
	i := 0
	for i < len(scalar) {
		c := scalar[i]
		if c == '\'' { // skip string literal
			i++
			for i < len(scalar) && scalar[i] != '\'' {
				i++
			}
			i++
			continue
		}
		if !isIdentStart(c) {
			i++
			continue
		}
		start := i
		for i < len(scalar) && isIdentChar(scalar[i]) {
			i++
		}
		word := scalar[start:i]
		if i < len(scalar) && scalar[i] == '.' && i+1 < len(scalar) && isIdentStart(scalar[i+1]) {
			i++ // consume '.'
			fstart := i
			for i < len(scalar) && isIdentChar(scalar[i]) {
				i++
			}
			ref := FieldRef{Dataset: word, Field: scalar[fstart:i]}
			if !seen[ref.String()] {
				seen[ref.String()] = true
				refs = append(refs, ref)
			}
			continue
		}
		// Bare identifier: allowed only for keywords and function calls.
		j := i
		for j < len(scalar) && unicode.IsSpace(rune(scalar[j])) {
			j++
		}
		if j < len(scalar) && scalar[j] == '(' {
			continue // function name
		}
		if sqlKeywords[strings.ToUpper(word)] {
			continue
		}
		if word == "*" {
			continue
		}
		return nil, fmt.Errorf("bare identifier %q in %q: metric scalars must qualify columns as dataset.field", word, orig)
	}
	return refs, nil
}

func isIdentStart(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

// RewriteRefs replaces every dataset.field reference in scalar with the
// string returned by repl. Replacement is textual but token-aware: string
// literals are preserved and only exact dataset.field tokens are replaced.
func RewriteRefs(scalar string, repl func(FieldRef) string) string {
	var b strings.Builder
	orig, scalar := scalar, mask(scalar)
	i := 0
	for i < len(scalar) {
		c := scalar[i]
		if c == '\'' {
			start := i
			i++
			for i < len(scalar) && scalar[i] != '\'' {
				i++
			}
			if i < len(scalar) {
				i++
			}
			b.WriteString(scalar[start:i])
			continue
		}
		if !isIdentStart(c) {
			b.WriteByte(orig[i])
			i++
			continue
		}
		start := i
		for i < len(scalar) && isIdentChar(scalar[i]) {
			i++
		}
		word := scalar[start:i]
		if i < len(scalar) && scalar[i] == '.' && i+1 < len(scalar) && isIdentStart(scalar[i+1]) {
			i++
			fstart := i
			for i < len(scalar) && isIdentChar(scalar[i]) {
				i++
			}
			b.WriteString(repl(FieldRef{Dataset: word, Field: scalar[fstart:i]}))
			continue
		}
		b.WriteString(word)
	}
	return b.String()
}

// QualifyBareColumns prefixes bare column identifiers in a scalar SQL
// expression (a field expression, written against a single dataset's
// physical columns) with the given quoted alias, quoting each column
// through the dialect's quote function. Function names, keywords,
// already-qualified identifiers, and string literals are left alone.
func QualifyBareColumns(scalar, quotedAlias string, quote func(string) string) string {
	if quote("x")[0] == '`' {
		scalar = StandardStrings(scalar)
	}
	return qualify(scalar, mask(scalar), quotedAlias, quote)
}

// QualifyPredicate does the same for a row filter that ParsePredicate accepts.
// Every name in it is a column, also one like current_user.
func QualifyPredicate(predicate, quotedAlias string, quote func(string) string) string {
	return qualify(predicate, predicate, quotedAlias, quote)
}

// qualify looks for columns in scalar, which is orig after mask, and copies the rest from orig.
func qualify(orig, scalar, quotedAlias string, quote func(string) string) string {
	var b strings.Builder
	i := 0
	for i < len(scalar) {
		c := scalar[i]
		if c == '\'' {
			start := i
			i++
			for i < len(scalar) && scalar[i] != '\'' {
				i++
			}
			if i < len(scalar) {
				i++
			}
			b.WriteString(scalar[start:i])
			continue
		}
		if !isIdentStart(c) {
			if c == quote("x")[0] { // a quoted column
				b.WriteString(quotedAlias + ".")
			}
			b.WriteByte(orig[i])
			i++
			continue
		}
		start := i
		for i < len(scalar) && isIdentChar(scalar[i]) {
			i++
		}
		word := scalar[start:i]
		// already qualified -- a.b, or a struct path a.b.c -- copy the whole
		// dotted chain untouched. Copying only "a." would leave "b" looking bare
		// and qualify it, giving a.`alias`.`b`.
		if i < len(scalar) && scalar[i] == '.' {
			for i < len(scalar) && (scalar[i] == '.' || isIdentChar(scalar[i])) {
				i++
			}
			b.WriteString(scalar[start:i])
			continue
		}
		j := i
		for j < len(scalar) && unicode.IsSpace(rune(scalar[j])) {
			j++
		}
		if (j < len(scalar) && scalar[j] == '(') || sqlKeywords[strings.ToUpper(word)] {
			b.WriteString(word)
			continue
		}
		if isNumeric(word) {
			b.WriteString(word)
			continue
		}
		b.WriteString(quotedAlias)
		b.WriteByte('.')
		b.WriteString(quote(word))
	}
	return b.String()
}

func isNumeric(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}
