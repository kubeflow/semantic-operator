package starrocks

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/kubeflow/semantic-operator/internal/emitter"
)

func TestRegistered(t *testing.T) {
	d, err := emitter.Get("starrocks")
	if err != nil {
		t.Fatal(err)
	}
	if d.Name() != "starrocks" {
		t.Fatalf("Name() = %q", d.Name())
	}
}

func TestLiteral(t *testing.T) {
	d := Dialect{}
	cases := []struct {
		in   any
		want string
	}{
		{nil, "NULL"},
		{"TX", "'TX'"},
		{"O'Brien", "'O''Brien'"},
		{`a\b`, `'a\\b'`},
		{true, "TRUE"},
		{int64(42), "42"},
		{float32(1.5), "1.5"},
		{float64(2001), "2001"},
		{float64(1.5), "1.5"},
		{time.Date(2001, 7, 19, 10, 30, 0, 0, time.UTC), "'2001-07-19 10:30:00'"},
	}
	for _, c := range cases {
		got, err := d.Literal(c.in)
		if err != nil {
			t.Errorf("Literal(%v): %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("Literal(%v) = %q, want %q", c.in, got, c.want)
		}
	}
	for _, bad := range []any{
		math.NaN(),
		math.Inf(1),
		math.Inf(-1),
		float32(math.NaN()),
		float32(math.Inf(1)),
		float32(math.Inf(-1)),
		struct{}{},
	} {
		if got, err := d.Literal(bad); err == nil {
			t.Errorf("Literal(%v) = %q, want error", bad, got)
		}
	}
}

func TestSQLAtoms(t *testing.T) {
	d := Dialect{}
	if got := d.DateTrunc("month", "`d`.`d_date`"); got != "DATE_TRUNC('month', `d`.`d_date`)" {
		t.Errorf("DateTrunc = %q", got)
	}
	if got := d.NullSafeEq("a", "b"); got != "a <=> b" {
		t.Errorf("NullSafeEq = %q", got)
	}
	if got := d.CreateSchema("`semantic_views`"); !strings.HasPrefix(got, "CREATE DATABASE IF NOT EXISTS ") {
		t.Errorf("CreateSchema = %q", got)
	}
}
