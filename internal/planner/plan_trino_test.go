package planner

import (
	"strings"
	"testing"

	"github.com/kubeflow/semantic-operator/api/v1alpha1"
	"github.com/kubeflow/semantic-operator/internal/emitter"
	_ "github.com/kubeflow/semantic-operator/internal/emitter/trino"
	"github.com/kubeflow/semantic-operator/internal/governance"
)

// These tests compile plans under a double-quote dialect and prove no
// MySQL-family backtick leaks out of the planner. The composite ratio path
// (CTE join, dedup subquery, val/mval columns) and governance row filters
// historically hardcoded backticks, so they get explicit coverage.

func trinoDialect(t *testing.T) emitter.Dialect {
	t.Helper()
	d, err := emitter.Get("trino")
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestTrinoSimplePlanHasNoBackticks(t *testing.T) {
	cm := compiled(t)
	plan, err := Build(cm, trinoDialect(t), Request{
		Metrics:    []string{"total_sales"},
		Dimensions: []string{"item.i_category"},
		Filters:    []Filter{{Field: "date_dim.d_year", Op: "=", Value: 2001}},
	}, governance.Single("admin"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plan.SQL, "`") {
		t.Fatalf("backtick leaked into trino SQL:\n%s", plan.SQL)
	}
	for _, want := range []string{
		`"iceberg"."osi_demo"."store_sales"`,
		`SUM("store_sales"."ss_ext_sales_price") AS "total_sales"`,
		`WHERE ("date_dim"."d_year" = 2001)`,
	} {
		if !strings.Contains(plan.SQL, want) {
			t.Errorf("missing %q in:\n%s", want, plan.SQL)
		}
	}
}

func TestTrinoCompositeRatioWithRowFilterHasNoBackticks(t *testing.T) {
	cm := compiled(t)
	// store_productivity splits into num/den CTEs; the denominator aggregates
	// store across a fan-out join, forcing the dedup subquery (t/mval/val).
	// The tx_analyst role adds a row-filter predicate, exercising
	// QualifyPredicate under the dialect quote function.
	plan, err := Build(cm, trinoDialect(t), Request{
		Metrics:    []string{"store_productivity"},
		Dimensions: []string{"store.s_state"},
	}, governance.Single("tx_analyst"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plan.SQL, "`") {
		t.Fatalf("backtick leaked into trino SQL:\n%s", plan.SQL)
	}
	for _, want := range []string{
		"UNION ALL",                  // parts are stacked
		`"val"`,                      // side-query output column
		`("store"."s_state" = 'TX')`, // governance row filter, dialect-quoted
		`"m_store_productivity_num"`, // CTE names quoted by dialect
	} {
		if !strings.Contains(plan.SQL, want) {
			t.Errorf("missing %q in:\n%s", want, plan.SQL)
		}
	}
}

func TestTrinoPlanIsDeterministic(t *testing.T) {
	cm := compiled(t)
	req := Request{
		Metrics:    []string{"customer_lifetime_value", "total_sales"},
		Dimensions: []string{"date_dim.d_year"},
	}
	a, err := Build(cm, trinoDialect(t), req, governance.Single("admin"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := Build(cm, trinoDialect(t), req, governance.Single("admin"))
	if err != nil {
		t.Fatal(err)
	}
	if a.SQL != b.SQL {
		t.Fatalf("same request produced different SQL:\n%s\n---\n%s", a.SQL, b.SQL)
	}
}

func TestTrinoOrderByMetricAndDimension(t *testing.T) {
	cm := compiled(t)
	plan, err := Build(cm, trinoDialect(t), Request{
		Metrics:    []string{"total_sales"},
		Dimensions: []string{"item.i_category"},
		OrderBy: []OrderByClause{
			{Field: "total_sales", Direction: "desc"},
			{Field: "item.i_category", Direction: "asc"},
		},
		Limit: 3,
	}, governance.Single("admin"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(plan.SQL, "ORDER BY 2 DESC, 1 ASC\nLIMIT 3") {
		t.Fatalf("unexpected Trino ordering:\n%s", plan.SQL)
	}
}

func TestTrinoMetricFilterUsesExpandedHavingExpression(t *testing.T) {
	cm := compiled(t)
	plan, err := Build(cm, trinoDialect(t), Request{
		Metrics:       []string{"total_sales"},
		Dimensions:    []string{"item.i_category"},
		MetricFilters: []MetricFilter{{Metric: "total_sales", Op: ">", Value: 1000}},
	}, governance.Single("admin"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plan.SQL, "`") {
		t.Fatalf("backtick leaked into Trino SQL:\n%s", plan.SQL)
	}
	want := `HAVING (SUM("store_sales"."ss_ext_sales_price") > 1000)`
	if !strings.Contains(plan.SQL, want) {
		t.Fatalf("missing expanded Trino HAVING predicate %q in:\n%s", want, plan.SQL)
	}
	if strings.Contains(plan.SQL, `HAVING "total_sales"`) {
		t.Fatalf("Trino HAVING cannot reference a SELECT alias:\n%s", plan.SQL)
	}
}

func TestTrinoCompositeMetricFilterUsesFinalValues(t *testing.T) {
	cm := compiled(t)
	plan, err := Build(cm, trinoDialect(t), Request{
		Metrics:       []string{"store_productivity"},
		Dimensions:    []string{"item.i_category"},
		MetricFilters: []MetricFilter{{Metric: "store_productivity", Op: "BETWEEN", Values: []any{1.5, 3.5}}},
		OrderBy:       []OrderByClause{{Field: "store_productivity", Direction: "desc"}},
		Limit:         4,
	}, governance.Single("admin"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plan.SQL, "`") {
		t.Fatalf("backtick leaked into Trino SQL:\n%s", plan.SQL)
	}
	want := `HAVING ((MAX("num_store_productivity") / NULLIF(MAX("den_store_productivity"), 0)) BETWEEN 1.5 AND 3.5)` +
		"\nORDER BY 2 DESC\nLIMIT 4"
	if !strings.Contains(plan.SQL, want) {
		t.Fatalf("missing final Trino composite predicate:\n%s", plan.SQL)
	}
}

// A field is a raw SQL scalar and a metric aggregates one: only their columns are
// qualified, everything around them reaches the engine as written.
func TestExpressionsReachTheEngineAsWritten(t *testing.T) {
	for _, tc := range []struct {
		d                         emitter.Dialect
		field, metric, dim, total string
	}{
		{testDialect(t), "array_map(x -> x + 1, i_sizes)", `SUM(CASE WHEN item.i_brand = "Acme" THEN store_sales.ss_net_profit END)`,
			"(array_map(x -> x + 1, `item`.`i_sizes`)) AS `item.probe`", "SUM(CASE WHEN `item`.`i_brand` = 'Acme' THEN `store_sales`.`ss_net_profit` END)"},
		{trinoDialect(t), "any_match(i_tags, t -> t = 'vip')", "SUM(CAST(store_sales.ss_net_profit AS DECIMAL(10, 2)))",
			`(any_match("item"."i_tags", t -> t = 'vip')) AS "item.probe"`, `SUM(CAST("store_sales"."ss_net_profit" AS DECIMAL(10, 2)))`},
	} {
		spec := testSpec()
		for i := range spec.Ossie.Datasets {
			if ds := &spec.Ossie.Datasets[i]; ds.Name == "item" {
				ds.Fields = append(ds.Fields, dimensionField("probe", tc.field))
			}
		}
		spec.Ossie.Metrics = append(spec.Ossie.Metrics, v1alpha1.Metric{Name: "probe", Expression: v1alpha1.Expression{
			Dialects: []v1alpha1.DialectExpression{{Dialect: "STARROCKS", Expression: tc.metric}}}})
		cm, err := Compile(spec, "semantic-system", "tpcds-retail")
		if err != nil {
			t.Fatal(err)
		}
		plan, err := Build(cm, tc.d, Request{Metrics: []string{"probe"}, Dimensions: []string{"item.probe"}}, governance.Single("admin"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(plan.SQL, tc.dim) || !strings.Contains(plan.SQL, tc.total) {
			t.Errorf("want %s and %s in\n%s", tc.dim, tc.total, plan.SQL)
		}
	}
}

// Without the qualifier, current_user would compare the user the operator connects as.
func TestRowFilterOnColumnNamedLikeFunction(t *testing.T) {
	spec := testSpec()
	for i := range spec.Governance.Roles {
		if r := &spec.Governance.Roles[i]; r.Name == "tx_analyst" {
			r.RowFilters[0].Predicate = "current_user = 'alice'"
		}
	}
	cm, err := Compile(spec, "semantic-system", "tpcds-retail")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := Build(cm, trinoDialect(t), Request{Metrics: []string{"total_sales"}}, governance.Single("tx_analyst"))
	if err != nil {
		t.Fatal(err)
	}
	if want := `("store"."current_user" = 'alice')`; !strings.Contains(plan.SQL, want) {
		t.Errorf("missing %s in:\n%s", want, plan.SQL)
	}
}
