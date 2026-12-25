package v1alpha1

import "testing"

// The metric grammar reads standard string literals, so a StarRocks expression is
// handed over with its own forms rewritten.
func TestSelectWritesStarRocksStringsInStandardForm(t *testing.T) {
	for in, want := range map[string]string{
		`SUM(CASE WHEN s.status = "paid" THEN s.amt END)`:  `SUM(CASE WHEN s.status = 'paid' THEN s.amt END)`,
		`COUNT(CASE WHEN s.name = 'Men\'s' THEN s.id END)`: `COUNT(CASE WHEN s.name = 'Men''s' THEN s.id END)`,
		"SUM(s.`Net \"A\"`) -- it's":                       "SUM(s.`Net \"A\"`) -- it's",
	} {
		e := Expression{Dialects: []DialectExpression{{Dialect: "STARROCKS", Expression: in}}}
		if got, _ := e.Select(); got != want {
			t.Errorf("Select(%s) = %s, want %s", in, got, want)
		}
	}
	e := Expression{Dialects: []DialectExpression{{Dialect: "ANSI_SQL", Expression: `s."Net"`}}}
	if got, _ := e.Select(); got != `s."Net"` {
		t.Errorf("an ANSI_SQL expression changed to %s", got)
	}
}
