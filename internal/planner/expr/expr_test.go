package expr

import (
	"fmt"
	"reflect"
	"testing"
)

func TestParseSimpleSum(t *testing.T) {
	m, err := Parse("SUM(store_sales.ss_ext_sales_price)")
	if err != nil {
		t.Fatal(err)
	}
	if m.Numerator.Func != "SUM" || m.Numerator.Distinct || m.Denominator != nil {
		t.Fatalf("unexpected parse: %+v", m)
	}
	want := []FieldRef{{Dataset: "store_sales", Field: "ss_ext_sales_price"}}
	if !reflect.DeepEqual(m.Numerator.Refs, want) {
		t.Fatalf("refs = %v, want %v", m.Numerator.Refs, want)
	}
}

func TestParseCountDistinct(t *testing.T) {
	m, err := Parse("COUNT(DISTINCT customer.c_customer_sk)")
	if err != nil {
		t.Fatal(err)
	}
	if m.Numerator.Func != "COUNT" || !m.Numerator.Distinct {
		t.Fatalf("unexpected parse: %+v", m)
	}
	if m.Numerator.Scalar != "customer.c_customer_sk" {
		t.Fatalf("scalar = %q", m.Numerator.Scalar)
	}
}

func TestParseRatio(t *testing.T) {
	m, err := Parse("SUM(store_sales.ss_ext_sales_price) / COUNT(DISTINCT customer.c_customer_sk)")
	if err != nil {
		t.Fatal(err)
	}
	if m.Denominator == nil || m.Denominator.Func != "COUNT" || !m.Denominator.Distinct {
		t.Fatalf("unexpected parse: %+v", m)
	}
	if got := m.Datasets(); !reflect.DeepEqual(got, []string{"customer", "store_sales"}) {
		t.Fatalf("datasets = %v", got)
	}
}

func TestParseRatioWithNullif(t *testing.T) {
	m, err := Parse("SUM(store_sales.ss_ext_sales_price) / NULLIF(SUM(store.s_number_employees), 0)")
	if err != nil {
		t.Fatal(err)
	}
	if m.Denominator == nil || m.Denominator.Func != "SUM" || m.Denominator.Scalar != "store.s_number_employees" {
		t.Fatalf("unexpected parse: %+v", m)
	}
}

func TestParseScalarExpression(t *testing.T) {
	m, err := Parse("SUM(store_sales.ss_quantity * store_sales.ss_sales_price)")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Numerator.Refs) != 2 {
		t.Fatalf("refs = %v", m.Numerator.Refs)
	}
}

func TestParseRejectsBareColumns(t *testing.T) {
	if _, err := Parse("SUM(ss_ext_sales_price)"); err == nil {
		t.Fatal("expected error for bare column")
	}
}

func TestParseRejectsUnknownFunction(t *testing.T) {
	if _, err := Parse("MEDIAN(store_sales.ss_quantity)"); err == nil {
		t.Fatal("expected error for unsupported aggregate")
	}
}

func TestParseRejectsTrailingInput(t *testing.T) {
	if _, err := Parse("SUM(a.b) + SUM(a.c)"); err == nil {
		t.Fatal("expected error for '+' operator outside grammar")
	}
}

func TestParseIsDeterministic(t *testing.T) {
	const in = "SUM(store_sales.ss_ext_sales_price) / NULLIF(SUM(store.s_number_employees), 0)"
	a, err := Parse(in)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Parse(in)
	if !reflect.DeepEqual(a, b) {
		t.Fatal("parse is not deterministic")
	}
}

func TestRewriteRefs(t *testing.T) {
	out := RewriteRefs("a.x * b.y + 'lit.eral'", func(r FieldRef) string {
		return "<" + r.String() + ">"
	})
	if out != "<a.x> * <b.y> + 'lit.eral'" {
		t.Fatalf("out = %q", out)
	}
}

func backtick(s string) string { return "`" + s + "`" }

func TestQualifyBareColumns(t *testing.T) {
	cases := map[string]string{
		"s_state = 'TX'":                     "`s`.`s_state` = 'TX'",
		"c_first_name || ' ' || c_last_name": "`s`.`c_first_name` || ' ' || `s`.`c_last_name`",
		"LOWER(email)":                       "LOWER(`s`.`email`)",
		"price > 100 AND qty IS NOT NULL":    "`s`.`price` > 100 AND `s`.`qty` IS NOT NULL",
	}
	for in, want := range cases {
		if got := QualifyBareColumns(in, "`s`", backtick); got != want {
			t.Errorf("QualifyBareColumns(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestQualifyBareColumnsUsesDialectQuote(t *testing.T) {
	quote := func(s string) string { return `"` + s + `"` }
	got := QualifyBareColumns("s_state = 'TX'", `"s"`, quote)
	if got != `"s"."s_state" = 'TX'` {
		t.Errorf("double-quote dialect: got %q", got)
	}
}

// A dotted path is already qualified (alias.column) or a struct path
// (column.subfield.subfield); either way it is copied whole, never split.
func TestQualifyBareColumnsCopiesDottedPathsWhole(t *testing.T) {
	q := func(s string) string { return "`" + s + "`" }
	cases := map[string]string{
		"address.zipCode":        "address.zipCode",
		"a.b.c":                  "a.b.c",
		"x + rs.address.zipCode": "`t`.`x` + rs.address.zipCode",
		"upper(s.name) = 'A.B'":  "upper(s.name) = 'A.B'",
		"plain":                  "`t`.`plain`",
	}
	for in, want := range cases {
		if got := QualifyBareColumns(in, "`t`", q); got != want {
			t.Errorf("QualifyBareColumns(%q) = %q, want %q", in, got, want)
		}
	}
}

// Only columns are qualified. A word that belongs to the SQL around them, to a
// literal or to a comment stays as written.
func TestQualifyBareColumnsReadsSQL(t *testing.T) {
	double := func(s string) string { return `"` + s + `"` }
	for _, tc := range []struct {
		name     string
		quote    func(string) string
		in, want string
	}{
		{"cast", backtick, "CAST(a AS DECIMAL(10, 2)) * 1e3", "CAST(`s`.`a` AS DECIMAL(10, 2)) * 1e3"},
		{"extract", backtick, "EXTRACT(YEAR FROM sold_at)", "EXTRACT(YEAR FROM `s`.`sold_at`)"},
		{"interval", backtick, "DATE_ADD(d, INTERVAL n DAY)", "DATE_ADD(`s`.`d`, INTERVAL `s`.`n` DAY)"},
		{"typed literal and comment", backtick, "d >= DATE '2026-01-31' /* gross */", "`s`.`d` >= DATE '2026-01-31' /* gross */"},
		{"line comment", backtick, "a -- net\n + b", "`s`.`a` -- net\n + `s`.`b`"},
		{"quoted column", backtick, "`Order Date` + year", "`s`.`Order Date` + `s`.`year`"},
		{"infix word", backtick, "name NOT RLIKE pattern AND regexp > 0", "`s`.`name` NOT RLIKE `s`.`pattern` AND `s`.`regexp` > 0"},
		{"column named like a keyword", backtick, "TRIM(leading) || trim(following)", "TRIM(`s`.`leading`) || trim(`s`.`following`)"},
		{"double-quoted string", backtick, `CASE WHEN state = "free" THEN a END`, "CASE WHEN `s`.`state` = 'free' THEN `s`.`a` END"},
		{"escaped quote", backtick, `note = 'it\'s' OR a`, "`s`.`note` = 'it''s' OR `s`.`a`"},
		{"starrocks lambda", backtick, "array_map(x -> x * rate, prices)", "array_map(x -> x * `s`.`rate`, `s`.`prices`)"},
		{"lambda with two parameters", backtick, "array_map((x, y) -> x * y, a, b)", "array_map((x, y) -> x * y, `s`.`a`, `s`.`b`)"},
		{"json arrow", backtick, "CAST(j->'$.a' AS INT)", "CAST(`s`.`j`->'$.a' AS INT)"},
		{"field of an element", backtick, "items[1].price", "`s`.`items`[1].price"},
		{"slice boundary", backtick, "time_slice(ts, INTERVAL 15 MINUTE, FLOOR)", "time_slice(`s`.`ts`, INTERVAL 15 MINUTE, FLOOR)"},
		{"accented name", backtick, "größe * 2", "`s`.`größe` * 2"},
		{"window", backtick, "SUM(a) OVER (PARTITION BY b ORDER BY d ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW)",
			"SUM(`s`.`a`) OVER (PARTITION BY `s`.`b` ORDER BY `s`.`d` ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW)"},
		{"quoted identifier", double, `contains(ARRAY['CA'], "State") AND d < CURRENT_DATE`, `contains(ARRAY['CA'], "s"."State") AND "s"."d" < CURRENT_DATE`},
		{"trino lambda", double, "any_match(scores, x -> x > threshold)", `any_match("s"."scores", x -> x > "s"."threshold")`},
		{"field of a call", double, "element_at(items, 1).price", `element_at("s"."items", 1).price`},
		{"returning type", double, "json_value(j, 'lax $.n' RETURNING BIGINT)", `json_value("s"."j", 'lax $.n' RETURNING BIGINT)`},
		{"time zone", double, "ts AT TIME ZONE 'UTC'", `"s"."ts" AT TIME ZONE 'UTC'`},
		{"backslash", double, `path = 'C:\' AND b = 'x'`, `"s"."path" = 'C:\' AND "s"."b" = 'x'`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := QualifyBareColumns(tc.in, tc.quote("s"), tc.quote); got != tc.want {
				t.Errorf("QualifyBareColumns(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// Every name in a row filter is a column, also one that is a function elsewhere.
func TestQualifyPredicateKeepsColumns(t *testing.T) {
	in := "current_user = 'alice' AND NOT (regexp IS NULL OR année IN (2025, 2026))"
	if _, err := ParsePredicate(in); err != nil {
		t.Fatal(err)
	}
	want := "`s`.`current_user` = 'alice' AND NOT (`s`.`regexp` IS NULL OR `s`.`année` IN (2025, 2026))"
	if got := QualifyPredicate(in, "`s`", backtick); got != want {
		t.Errorf("QualifyPredicate(%q) = %q, want %q", in, got, want)
	}
}

func TestParseReadsSQL(t *testing.T) {
	for _, tc := range []struct{ name, in, refs, want string }{
		{"cast and extract", `SUM(CASE WHEN EXTRACT(YEAR FROM a.d) = 2026 AND a.note != 'x.y' THEN CAST(a.amt AS DECIMAL(10, 2)) * 1e3 END)`,
			"[a.d a.note a.amt]", `CASE WHEN EXTRACT(YEAR FROM <d>) = 2026 AND <note> != 'x.y' THEN CAST(<amt> AS DECIMAL(10, 2)) * 1e3 END`},
		{"lambda", "SUM(reduce(a.items, 0, (n, x) -> n + x.qty, n -> n))", "[a.items]", "reduce(<items>, 0, (n, x) -> n + x.qty, n -> n)"},
		{"field of an element", "SUM(a.items[1].price)", "[a.items]", "<items>[1].price"},
		{"field of a row", "SUM(a.totals.net)", "[a.totals]", "<totals>.net"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := Parse(tc.in)
			if err != nil {
				t.Fatal(err)
			}
			if got := fmt.Sprint(m.Numerator.Refs); got != tc.refs {
				t.Errorf("refs = %s, want %s", got, tc.refs)
			}
			if got := RewriteRefs(m.Numerator.Scalar, func(r FieldRef) string { return "<" + r.Field + ">" }); got != tc.want {
				t.Errorf("RewriteRefs = %s, want %s", got, tc.want)
			}
		})
	}
	// A column must stay dataset-qualified however it is quoted or named.
	for _, in := range []string{`SUM(a.x + "qty")`, "SUM(a.x + `qty`)", "SUM(a.x + following)", "SUM(a.x -- net)"} {
		if _, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) accepted an unqualified column", in)
		}
	}
}
