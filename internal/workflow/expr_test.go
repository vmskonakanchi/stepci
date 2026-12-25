package workflow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func evalCond(t *testing.T, src string, ctx *EvalContext) bool {
	t.Helper()
	c, err := ParseCondition(src)
	if err != nil {
		t.Fatalf("ParseCondition(%q): %v", src, err)
	}
	return c.Eval(ctx)
}

func TestConditionStatusFunctionsTruthTable(t *testing.T) {
	ok := &EvalContext{}
	failed := &EvalContext{Failed: true}
	cancelled := &EvalContext{Cancelled: true}
	cancelledAfterFail := &EvalContext{Failed: true, Cancelled: true}

	tests := []struct {
		expr string
		ctx  *EvalContext
		want bool
	}{
		{"success()", ok, true},
		{"success()", failed, false},
		{"success()", cancelled, false},
		{"failure()", ok, false},
		{"failure()", failed, true},
		{"failure()", cancelled, false},
		{"failure()", cancelledAfterFail, false},
		{"always()", ok, true},
		{"always()", failed, true},
		{"always()", cancelled, true},
		{"cancelled()", ok, false},
		{"cancelled()", failed, false},
		{"cancelled()", cancelled, true},
		// Function names are case-insensitive.
		{"Success()", ok, true},
		{"ALWAYS()", failed, true},
		// Combinations.
		{"success() || failure()", failed, true},
		{"!success()", failed, true},
		{"!failure()", ok, true},
		{"always() && !cancelled()", failed, true},
		{"always() && !cancelled()", cancelled, false},
	}
	for _, tc := range tests {
		if got := evalCond(t, tc.expr, tc.ctx); got != tc.want {
			t.Errorf("%q (failed=%v cancelled=%v) = %v, want %v", tc.expr, tc.ctx.Failed, tc.ctx.Cancelled, got, tc.want)
		}
	}
}

func TestConditionImplicitSuccess(t *testing.T) {
	ok := &EvalContext{}
	failed := &EvalContext{Failed: true}
	cancelled := &EvalContext{Cancelled: true}

	// With no status function, the expression is wrapped as success() && (<expr>).
	for _, src := range []string{"true", "1 == 1", "'a' == 'A'"} {
		if !evalCond(t, src, ok) {
			t.Errorf("%q should run while the job is succeeding", src)
		}
		if evalCond(t, src, failed) {
			t.Errorf("%q should be skipped after a failure (implicit success())", src)
		}
		if evalCond(t, src, cancelled) {
			t.Errorf("%q should be skipped after cancellation (implicit success())", src)
		}
	}
	if evalCond(t, "false", ok) {
		t.Error("false must skip")
	}
	// An explicit status function anywhere in the expression disables the implicit wrapper.
	if !evalCond(t, "always() && true", failed) {
		t.Error("always() must run after failure")
	}
	if !evalCond(t, "true && failure()", failed) {
		t.Error("an expression naming failure() must not get an implicit success()")
	}
	if !evalCond(t, "!(true && success())", failed) {
		t.Error("a nested status function counts as explicit")
	}
}

func TestConditionOperatorPrecedence(t *testing.T) {
	ok := &EvalContext{}
	tests := []struct {
		expr string
		want bool
	}{
		// && binds tighter than ||.
		{"true || false && false", true},
		{"(true || false) && false", false},
		{"false && false || true", true},
		{"false && (false || true)", false},
		// ! binds tighter than ==.
		{"!true == false", true},
		{"!(true == false)", true},
		{"!false == false", false},
		{"!true != true", true},
		// == binds tighter than &&.
		{"1 == 1 && 2 == 2", true},
		{"1 == 2 && 2 == 2", false},
		{"'a' == 'b' || 'c' == 'c'", true},
		// Chained and double negation.
		{"!!true", true},
		{"!!!true", false},
		{"1 == 1 == true", true},
		{"((true))", true},
	}
	for _, tc := range tests {
		if got := evalCond(t, tc.expr, ok); got != tc.want {
			t.Errorf("%q = %v, want %v", tc.expr, got, tc.want)
		}
	}
}

func TestConditionEqualitySemantics(t *testing.T) {
	ok := &EvalContext{}
	tests := []struct {
		expr string
		want bool
	}{
		// Case-insensitive string comparison.
		{"'ABC' == 'abc'", true},
		{"'Hello' != 'hello'", false},
		{"'a' == 'b'", false},
		{"'a' != 'b'", true},
		// Escaped quote.
		{"'it''s' == 'IT''S'", true},
		{"'''' == ''''", true},
		// Literals.
		{"null == null", true},
		{"true == true", true},
		{"true == false", false},
		{"1 == 1.0", true},
		{"1 != 2", true},
		{"-1 == -1", true},
		{"0.5 == .5", true},
		{"1e2 == 100", true},
		{"TRUE == true", true},
		{"Null == null", true},
		// Cross-type comparison coerces both sides to numbers.
		{"null == 0", true},
		{"null == ''", true},
		{"true == 1", true},
		{"false == 0", true},
		{"'1' == 1", true},
		{"'' == 0", true},
		{"'abc' == 1", false},
		{"'abc' == 0", false},
		{"'abc' == null", false},
		{"'true' == true", false}, // 'true' is not numeric, so NaN
		// Truthiness of values.
		{"''", false},
		{"'x'", true},
		{"0", false},
		{"1", true},
		{"null", false},
		{"'false'", true},
	}
	for _, tc := range tests {
		if got := evalCond(t, tc.expr, ok); got != tc.want {
			t.Errorf("%q = %v, want %v", tc.expr, got, tc.want)
		}
	}
}

func TestConditionLogicReturnsOperands(t *testing.T) {
	ok := &EvalContext{Env: map[string]string{"A": "", "B": "x"}}
	// `||` yields the first truthy operand, `&&` the first falsy one, as in GitHub Actions.
	if !evalCond(t, "env.A || env.B == 'x'", ok) {
		t.Error("env.A || (env.B == 'x') should be true")
	}
	if !evalCond(t, "(env.A || env.B) == 'X'", ok) {
		t.Error("(env.A || env.B) should yield B and compare equal ignoring case")
	}
	if evalCond(t, "(env.B && env.A) == 'x'", ok) {
		t.Error("(env.B && env.A) should yield the falsy A")
	}
}

func TestConditionContextLookups(t *testing.T) {
	ctx := &EvalContext{
		Env: map[string]string{"DEPLOY": "yes", "EMPTY": ""},
		Outputs: StepOutputs{
			"build": {"version": "1.2.3", "flag": "true"},
		},
		Steps: map[string]StepStatus{
			"build":  {Outcome: StatusSuccess, Conclusion: StatusSuccess},
			"flaky":  {Outcome: StatusFailure, Conclusion: StatusSuccess},
			"skippy": {Outcome: StatusSkipped, Conclusion: StatusSkipped},
		},
	}
	tests := []struct {
		expr string
		want bool
	}{
		{"env.DEPLOY == 'yes'", true},
		{"env.DEPLOY == 'YES'", true},
		{"env.EMPTY == ''", true},
		{"env.MISSING == ''", true},
		{"env.EMPTY", false},
		{"steps.build.outputs.version == '1.2.3'", true},
		{"steps.build.outputs.version == '9'", false},
		{"steps.build.outputs.missing == ''", true},
		{"steps.nope.outputs.version == ''", true},
		{"steps.build.outputs.flag", true},
		{"steps.build.outcome == 'success'", true},
		{"steps.build.conclusion == 'success'", true},
		{"steps.flaky.outcome == 'failure'", true},
		{"steps.flaky.conclusion == 'success'", true},
		{"steps.skippy.outcome == 'skipped'", true},
		{"steps.skippy.conclusion != 'skipped'", false},
		// Unknown step or context yields null.
		{"steps.nope.outcome == null", true},
		{"steps.nope.outcome", false},
		{"github.ref == null", true},
		{"matrix.os == null", true},
		// Step ids may contain hyphens and underscores.
		{"steps.build.outcome == 'success' && env.DEPLOY", true},
	}
	for _, tc := range tests {
		if got := evalCond(t, tc.expr, ctx); got != tc.want {
			t.Errorf("%q = %v, want %v", tc.expr, got, tc.want)
		}
	}

	hyphen := &EvalContext{Outputs: StepOutputs{"my-step_1": {"k": "v"}}}
	if !evalCond(t, "steps.my-step_1.outputs.k == 'v'", hyphen) {
		t.Error("hyphenated step id lookup failed")
	}
}

func TestConditionOuterWrapper(t *testing.T) {
	failed := &EvalContext{Failed: true}
	for _, src := range []string{"failure()", "${{ failure() }}", "${{failure()}}", "  ${{ failure() }}  "} {
		c, err := ParseCondition(src)
		if err != nil {
			t.Fatalf("ParseCondition(%q): %v", src, err)
		}
		if !c.Eval(failed) {
			t.Errorf("%q should run after a failure", src)
		}
		if c.Source != "failure()" {
			t.Errorf("%q: Source = %q, want wrapper removed", src, c.Source)
		}
	}
	c, err := ParseCondition("${{ env.X == '}}' }}")
	if err != nil {
		t.Fatalf("closing braces inside a string must be fine: %v", err)
	}
	if !c.Eval(&EvalContext{Env: map[string]string{"X": "}}"}}) {
		t.Error("env.X == '}}' should be true")
	}
}

func TestConditionParseErrors(t *testing.T) {
	tests := []struct {
		src     string
		wantMsg string
	}{
		{"", "empty expression"},
		{"${{ }}", "empty expression"},
		{"${{ a }} && ${{ b }}", "may only wrap"},
		{"success(", "takes no arguments"},
		{"success(1)", "takes no arguments"},
		{"contains(env.A, 'x')", "unsupported function"},
		{"startsWith(github.ref, 'refs/')", "unsupported function"},
		{"(true", `expected ")"`},
		{"true)", "unexpected"},
		{"true &&", "unexpected end of expression"},
		{"== true", "unexpected"},
		{"'unterminated", "unterminated string"},
		{"true & false", "unexpected character"},
		{"a = b", "unexpected character"},
		{"env.", "expected a name"},
		{"1.2.3", "invalid number"},
		{"true false", "unexpected"},
	}
	for _, tc := range tests {
		_, err := ParseCondition(tc.src)
		if err == nil {
			t.Errorf("ParseCondition(%q): expected an error containing %q", tc.src, tc.wantMsg)
			continue
		}
		if !strings.Contains(err.Error(), tc.wantMsg) {
			t.Errorf("ParseCondition(%q) error = %q, want it to contain %q", tc.src, err, tc.wantMsg)
		}
	}
}

func TestStepIfFieldLoadsFromYAML(t *testing.T) {
	src := `name: x
on: push
jobs:
  build:
    runs-on: ubuntu-latest
    steps:
      - run: echo a
      - if: false
        run: echo b
      - if: ${{ failure() }}
        run: echo c
      - if: steps.s.outputs.k == 'v' && env.A != ''
        run: echo d
`
	path := filepath.Join(t.TempDir(), "ci.yml")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	wf, err := LoadWorkflow(path)
	if err != nil {
		t.Fatal(err)
	}
	_, job, err := wf.SelectJob("build")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"", "false", "${{ failure() }}", "steps.s.outputs.k == 'v' && env.A != ''"}
	for i, w := range want {
		if job.Steps[i].If != w {
			t.Errorf("step %d If = %q, want %q", i+1, job.Steps[i].If, w)
		}
		if w == "" {
			continue
		}
		if _, err := ParseCondition(job.Steps[i].If); err != nil {
			t.Errorf("step %d: %v", i+1, err)
		}
	}
}
