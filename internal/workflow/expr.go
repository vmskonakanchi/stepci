package workflow

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// This file implements the subset of the GitHub Actions expression language used in
// step-level `if:` conditions:
//
//	status functions   success() failure() always() cancelled()
//	operators          ! == != && || ( )
//	literals           'str' (with '' escape), true, false, null, numbers
//	contexts           env.<key>
//	                   steps.<id>.outputs.<key>
//	                   steps.<id>.outcome | steps.<id>.conclusion
//
// Precedence, highest to lowest: parentheses, !, == !=, &&, ||.
// Lookups into contexts that stepci does not provide evaluate to null.

// StepStatus is the result of a step that has already run in this session.
type StepStatus struct {
	// Outcome is the result before continue-on-error is applied.
	Outcome string
	// Conclusion is the result after continue-on-error is applied.
	Conclusion string
}

// Step result values used for outcome and conclusion.
const (
	StatusSuccess   = "success"
	StatusFailure   = "failure"
	StatusCancelled = "cancelled"
	StatusSkipped   = "skipped"
)

// EvalContext is the state an `if:` expression is evaluated against.
type EvalContext struct {
	// Failed is true once any earlier step has failed (continue-on-error excluded).
	Failed bool
	// Cancelled is true after the user aborted the session.
	Cancelled bool
	Env       map[string]string
	Outputs   StepOutputs
	Steps     map[string]StepStatus
}

// Condition is a parsed `if:` expression.
type Condition struct {
	// Source is the expression text with any outer ${{ }} wrapper removed.
	Source      string
	root        exprNode
	hasStatusFn bool
}

// ParseCondition parses an `if:` expression. An outer ${{ ... }} wrapper is optional.
func ParseCondition(src string) (*Condition, error) {
	inner, err := stripExprWrapper(src)
	if err != nil {
		return nil, err
	}
	toks, err := lexExpr(inner)
	if err != nil {
		return nil, err
	}
	p := &exprParser{toks: toks, src: inner}
	root, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if t := p.peek(); t.kind != tokEOF {
		return nil, p.errAt(t, "unexpected %s", t.describe())
	}
	return &Condition{Source: inner, root: root, hasStatusFn: p.sawStatusFn}, nil
}

// Eval reports whether the step should run. When the expression calls no status function,
// it is evaluated as `success() && (<expr>)`, as GitHub Actions does.
func (c *Condition) Eval(ctx *EvalContext) bool {
	if ctx == nil {
		ctx = &EvalContext{}
	}
	if !c.hasStatusFn && (ctx.Failed || ctx.Cancelled) {
		return false
	}
	return c.root.eval(ctx).truthy()
}

func stripExprWrapper(src string) (string, error) {
	s := strings.TrimSpace(src)
	if strings.HasPrefix(s, "${{") && strings.HasSuffix(s, "}}") {
		s = strings.TrimSpace(s[3 : len(s)-2])
		if strings.Contains(s, "${{") {
			return "", fmt.Errorf("invalid if expression %q: ${{ }} may only wrap the whole expression", src)
		}
	}
	if s == "" {
		return "", fmt.Errorf("invalid if expression %q: empty expression", src)
	}
	return s, nil
}

// ---------------------------------------------------------------- values

type valKind int

const (
	kindNull valKind = iota
	kindBool
	kindNum
	kindStr
)

type exprValue struct {
	kind valKind
	b    bool
	n    float64
	s    string
}

func nullVal() exprValue         { return exprValue{kind: kindNull} }
func boolVal(b bool) exprValue   { return exprValue{kind: kindBool, b: b} }
func numVal(n float64) exprValue { return exprValue{kind: kindNum, n: n} }
func strVal(s string) exprValue  { return exprValue{kind: kindStr, s: s} }
func (v exprValue) truthy() bool {
	switch v.kind {
	case kindBool:
		return v.b
	case kindNum:
		return v.n != 0 && !math.IsNaN(v.n)
	case kindStr:
		return v.s != ""
	}
	return false
}

var numberString = regexp.MustCompile(`^[+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?$`)

// toNumber applies GitHub's coercion rules: null is 0, booleans are 0 or 1, an empty
// string is 0, a numeric string is its value, and anything else is NaN.
func (v exprValue) toNumber() float64 {
	switch v.kind {
	case kindNum:
		return v.n
	case kindBool:
		if v.b {
			return 1
		}
		return 0
	case kindStr:
		s := strings.TrimSpace(v.s)
		if s == "" {
			return 0
		}
		if numberString.MatchString(s) {
			if f, err := strconv.ParseFloat(s, 64); err == nil {
				return f
			}
		}
		return math.NaN()
	}
	return 0
}

// looseEqual implements `==`. Values of the same type compare directly (strings ignore
// case). Values of different types are both coerced to numbers.
func looseEqual(a, b exprValue) bool {
	if a.kind == b.kind {
		switch a.kind {
		case kindNull:
			return true
		case kindBool:
			return a.b == b.b
		case kindNum:
			return a.n == b.n
		case kindStr:
			return strings.EqualFold(a.s, b.s)
		}
	}
	return a.toNumber() == b.toNumber()
}

// ---------------------------------------------------------------- AST

type exprNode interface {
	eval(ctx *EvalContext) exprValue
}

type literalNode struct{ val exprValue }

func (n literalNode) eval(*EvalContext) exprValue { return n.val }

type notNode struct{ operand exprNode }

func (n notNode) eval(ctx *EvalContext) exprValue { return boolVal(!n.operand.eval(ctx).truthy()) }

type eqNode struct {
	left, right exprNode
	negate      bool
}

func (n eqNode) eval(ctx *EvalContext) exprValue {
	eq := looseEqual(n.left.eval(ctx), n.right.eval(ctx))
	return boolVal(eq != n.negate)
}

// logicNode implements && and ||. Like GitHub, it yields one of its operands, not a bool.
type logicNode struct {
	left, right exprNode
	and         bool
}

func (n logicNode) eval(ctx *EvalContext) exprValue {
	l := n.left.eval(ctx)
	if l.truthy() != n.and {
		return l
	}
	return n.right.eval(ctx)
}

type statusFnNode struct{ name string }

func (n statusFnNode) eval(ctx *EvalContext) exprValue {
	switch n.name {
	case "success":
		return boolVal(!ctx.Failed && !ctx.Cancelled)
	case "failure":
		return boolVal(ctx.Failed && !ctx.Cancelled)
	case "cancelled":
		return boolVal(ctx.Cancelled)
	}
	return boolVal(true) // always
}

type lookupNode struct{ path []string }

func (n lookupNode) eval(ctx *EvalContext) exprValue {
	switch strings.ToLower(n.path[0]) {
	case "env":
		if len(n.path) == 2 {
			if v, ok := ctx.Env[n.path[1]]; ok {
				return strVal(v)
			}
			return strVal("")
		}
	case "steps":
		if len(n.path) >= 3 {
			id := n.path[1]
			switch strings.ToLower(n.path[2]) {
			case "outputs":
				if len(n.path) == 4 {
					return strVal(ctx.Outputs.Get(id, n.path[3]))
				}
			case "outcome":
				if st, ok := ctx.Steps[id]; ok && len(n.path) == 3 {
					return strVal(st.Outcome)
				}
			case "conclusion":
				if st, ok := ctx.Steps[id]; ok && len(n.path) == 3 {
					return strVal(st.Conclusion)
				}
			}
		}
	}
	return nullVal()
}

// ---------------------------------------------------------------- lexer

type tokKind int

const (
	tokEOF tokKind = iota
	tokIdent
	tokString
	tokNumber
	tokLParen
	tokRParen
	tokDot
	tokComma
	tokNot
	tokEq
	tokNeq
	tokAnd
	tokOr
)

type exprToken struct {
	kind tokKind
	text string // identifier name, decoded string, or number text
	pos  int
}

func (t exprToken) describe() string {
	switch t.kind {
	case tokEOF:
		return "end of expression"
	case tokString:
		return fmt.Sprintf("string '%s'", t.text)
	case tokIdent, tokNumber:
		return fmt.Sprintf("%q", t.text)
	}
	return fmt.Sprintf("%q", t.text)
}

func isIdentStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isIdentPart(c byte) bool { return isIdentStart(c) || isDigit(c) || c == '-' }

func lexExpr(src string) ([]exprToken, error) {
	var toks []exprToken
	i := 0
	for i < len(src) {
		c := src[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '(':
			toks = append(toks, exprToken{tokLParen, "(", i})
			i++
		case c == ')':
			toks = append(toks, exprToken{tokRParen, ")", i})
			i++
		case c == '.' && !(i+1 < len(src) && isDigit(src[i+1])):
			toks = append(toks, exprToken{tokDot, ".", i})
			i++
		case c == ',':
			toks = append(toks, exprToken{tokComma, ",", i})
			i++
		case c == '!':
			if i+1 < len(src) && src[i+1] == '=' {
				toks = append(toks, exprToken{tokNeq, "!=", i})
				i += 2
			} else {
				toks = append(toks, exprToken{tokNot, "!", i})
				i++
			}
		case c == '=' && i+1 < len(src) && src[i+1] == '=':
			toks = append(toks, exprToken{tokEq, "==", i})
			i += 2
		case c == '&' && i+1 < len(src) && src[i+1] == '&':
			toks = append(toks, exprToken{tokAnd, "&&", i})
			i += 2
		case c == '|' && i+1 < len(src) && src[i+1] == '|':
			toks = append(toks, exprToken{tokOr, "||", i})
			i += 2
		case c == '\'':
			start := i
			i++
			var sb strings.Builder
			closed := false
			for i < len(src) {
				if src[i] == '\'' {
					if i+1 < len(src) && src[i+1] == '\'' {
						sb.WriteByte('\'')
						i += 2
						continue
					}
					closed = true
					i++
					break
				}
				sb.WriteByte(src[i])
				i++
			}
			if !closed {
				return nil, fmt.Errorf("invalid if expression %q: unterminated string starting at position %d", src, start+1)
			}
			toks = append(toks, exprToken{tokString, sb.String(), start})
		case isDigit(c) || c == '.' || (c == '-' && i+1 < len(src) && (isDigit(src[i+1]) || src[i+1] == '.')):
			start := i
			i++
			for i < len(src) && (isDigit(src[i]) || src[i] == '.' || src[i] == 'e' || src[i] == 'E' ||
				((src[i] == '+' || src[i] == '-') && (src[i-1] == 'e' || src[i-1] == 'E'))) {
				i++
			}
			text := src[start:i]
			if _, err := strconv.ParseFloat(text, 64); err != nil {
				return nil, fmt.Errorf("invalid if expression %q: invalid number %q at position %d", src, text, start+1)
			}
			toks = append(toks, exprToken{tokNumber, text, start})
		case isIdentStart(c):
			start := i
			for i < len(src) && isIdentPart(src[i]) {
				i++
			}
			toks = append(toks, exprToken{tokIdent, src[start:i], start})
		default:
			return nil, fmt.Errorf("invalid if expression %q: unexpected character %q at position %d", src, string(c), i+1)
		}
	}
	toks = append(toks, exprToken{tokEOF, "", len(src)})
	return toks, nil
}

// ---------------------------------------------------------------- parser

type exprParser struct {
	toks        []exprToken
	pos         int
	src         string
	sawStatusFn bool
}

func (p *exprParser) peek() exprToken { return p.toks[p.pos] }

func (p *exprParser) next() exprToken {
	t := p.toks[p.pos]
	if t.kind != tokEOF {
		p.pos++
	}
	return t
}

func (p *exprParser) errAt(t exprToken, format string, args ...any) error {
	return fmt.Errorf("invalid if expression %q: %s at position %d", p.src, fmt.Sprintf(format, args...), t.pos+1)
}

// or := and ('||' and)*
func (p *exprParser) parseOr() (exprNode, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokOr {
		p.next()
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = logicNode{left: left, right: right, and: false}
	}
	return left, nil
}

// and := equality ('&&' equality)*
func (p *exprParser) parseAnd() (exprNode, error) {
	left, err := p.parseEquality()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokAnd {
		p.next()
		right, err := p.parseEquality()
		if err != nil {
			return nil, err
		}
		left = logicNode{left: left, right: right, and: true}
	}
	return left, nil
}

// equality := unary (('==' | '!=') unary)*
func (p *exprParser) parseEquality() (exprNode, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokEq || p.peek().kind == tokNeq {
		op := p.next()
		right, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		left = eqNode{left: left, right: right, negate: op.kind == tokNeq}
	}
	return left, nil
}

// unary := '!' unary | primary
func (p *exprParser) parseUnary() (exprNode, error) {
	if p.peek().kind == tokNot {
		p.next()
		operand, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return notNode{operand: operand}, nil
	}
	return p.parsePrimary()
}

// primary := literal | '(' or ')' | name '(' ')' | name ('.' name)*
func (p *exprParser) parsePrimary() (exprNode, error) {
	t := p.next()
	switch t.kind {
	case tokString:
		return literalNode{strVal(t.text)}, nil
	case tokNumber:
		f, _ := strconv.ParseFloat(t.text, 64)
		return literalNode{numVal(f)}, nil
	case tokLParen:
		inner, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		if c := p.next(); c.kind != tokRParen {
			return nil, p.errAt(c, "expected \")\" but found %s", c.describe())
		}
		return inner, nil
	case tokIdent:
		lower := strings.ToLower(t.text)
		if p.peek().kind == tokLParen {
			return p.parseCall(t, lower)
		}
		switch lower {
		case "true":
			return literalNode{boolVal(true)}, nil
		case "false":
			return literalNode{boolVal(false)}, nil
		case "null":
			return literalNode{nullVal()}, nil
		}
		path := []string{t.text}
		for p.peek().kind == tokDot {
			p.next()
			part := p.next()
			if part.kind != tokIdent {
				return nil, p.errAt(part, "expected a name after \".\" but found %s", part.describe())
			}
			path = append(path, part.text)
		}
		return lookupNode{path: path}, nil
	}
	return nil, p.errAt(t, "unexpected %s", t.describe())
}

func (p *exprParser) parseCall(name exprToken, lower string) (exprNode, error) {
	p.next() // "("
	switch lower {
	case "success", "failure", "always", "cancelled":
	default:
		return nil, p.errAt(name, "unsupported function %q (supported: success, failure, always, cancelled)", name.text)
	}
	if c := p.next(); c.kind != tokRParen {
		return nil, p.errAt(c, "%s() takes no arguments", lower)
	}
	p.sawStatusFn = true
	return statusFnNode{name: lower}, nil
}
