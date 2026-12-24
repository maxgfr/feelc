package feel

// for FEEL syntax refer to https://learn-dmn-in-15-minutes.com/learn/the-feel-language.html
// for BNF forms and handbook refer to https://kiegroup.github.io/dmn-feel-handbook

import (
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
)

type UnexpectedToken struct {
	token   ScannerToken
	callers []string
	expects []string
}

func NewUnexpectedToken(token ScannerToken, callers []string, expects []string) *UnexpectedToken {
	return &UnexpectedToken{token: token, callers: callers, expects: expects}
}

func (self UnexpectedToken) Error() string {
	return fmt.Sprintf(
		"unexpected %s %s, at %d %d, expect %s\ncallers:\n%s\n",
		self.token.Kind, self.token.Value,
		self.token.Pos.Row, self.token.Pos.Column,
		strings.Join(self.expects, ", "),
		strings.Join(self.callers, "\n"),
	)
}

func hasDupName(names []string) (bool, string) {
	nameSet := make(map[string]bool)
	for _, name := range names {
		if _, ok := nameSet[name]; ok {
			return true, name
		}
		nameSet[name] = true
	}
	return false, ""
}

func ParseString(input string) (Node, error) {
	return ParseStringWithNames(input, nil)
}

// ParseStringWithNames is ParseString for a model that declares the given names. A keyword ends the name in
// front of it (`a and b` is two names), except where the text goes on as one of these (`terms and conditions`).
func ParseStringWithNames(input string, names Names) (Node, error) {
	parser := NewParser(NewScanner(input))
	parser.names = names
	return parser.Parse()
}

// maxParseDepth bounds the recursion depth of the recursive-descent parser. Untrusted source text
// reaches the parser over HTTP (POST /v1/run, /v1/verify, /v1/graph, …); deeply nested input such as
// 1+(2+(3+…)), a[b[c[…]]], [[[[…]]]], {a:{b:{…}}}, or comma-chained `for` would otherwise overflow the
// goroutine stack — a FATAL crash that recover() cannot catch (it kills the whole process). We fail
// cleanly with an error instead. The bound is well below ir/codec.go's maxDecodeDepth=1000 because each
// AST level here descends through several precedence frames (expression→inOp→…→singleElement), so a
// level consumes much more stack than one codec frame. 400 is vastly more than any legitimate rule cell
// (which nests <10 deep) yet fires long before the OS stack limit.
const maxParseDepth = 400

type Parser struct {
	scanner *Scanner
	depth   int // current recursion depth (bounded by maxParseDepth; guards against stack overflow)
	names   Names
}

// Names holds the declared names that have a keyword after their first word (true), and the texts these names
// start with (false).
type Names map[string]bool

// maxNameWords bounds how far the parser looks ahead at each keyword.
const maxNameWords = 16

// Add records a declared name, if the parser needs to know it.
func (n Names) Add(name string) {
	words := strings.Split(strings.TrimSpace(name), " ")
	if len(words) < 2 || len(words) > maxNameWords ||
		!slices.ContainsFunc(words[1:], func(w string) bool { return containsKeywords(afterName, w) }) {
		return
	}
	for i := 1; i <= len(words); i++ {
		start := strings.Join(words[:i], " ")
		n[start] = n[start] || i == len(words)
	}
}

// afterName are the keywords that can follow an operand.
var afterName = []string{"and", "or", "in", "then", "else", "return", "satisfies"}

func NewParser(scanner *Scanner) *Parser {
	return &Parser{
		scanner: scanner,
	}
}

// enter increments the recursion depth and reports an error if the parser has nested too deeply. Each
// guarded entry pairs it with a deferred leave(). Returning an error (rather than panicking) lets the
// depth limit surface through the normal diag error path as a clean compile error.
func (p *Parser) enter() error {
	p.depth++
	if p.depth > maxParseDepth {
		return fmt.Errorf("expression nested too deeply (> %d levels)", maxParseDepth)
	}
	return nil
}

func (p *Parser) leave() { p.depth-- }

func (p Parser) Unexpected(expects ...string) *UnexpectedToken {
	// extract caller stack dump
	pc := make([]uintptr, 10)
	n := runtime.Callers(2, pc)
	var callers []string
	if n > 0 {
		pc = pc[:n]
		frames := runtime.CallersFrames(pc)
		for {
			frame, more := frames.Next()
			callers = append(callers, fmt.Sprintf("%s:%d", frame.Function, frame.Line))
			if !more {
				break
			}
		}
	}
	return NewUnexpectedToken(p.CurrentToken(), callers, expects)
}

func (p Parser) CurrentToken() ScannerToken {
	return p.scanner.Current()
}

func (p *Parser) Parse() (Node, error) {
	err := p.scanner.Next()
	if err != nil {
		return nil, err
	}
	var exps []Node

	for !p.CurrentToken().Expect(TokenEOF) {
		if p.CurrentToken().Expect(";") {
			err = p.scanner.Next()
			if err != nil {
				return nil, err
			}
		} else {
			exp, err := p.parseUnaryTest()
			if err != nil {
				return nil, err
			}
			exps = append(exps, exp)
		}
	}

	if len(exps) == 1 {
		return exps[0], nil
	} else {
		return &ExprList{
			Elements: exps,
		}, nil
	}
}

func (p Parser) startTextRange() TextRange {
	return TextRange{Start: p.CurrentToken().Pos}
}

func (p *Parser) parseUnaryTestElement() (Node, error) {
	if p.CurrentToken().Expect(">", ">=", "<", "<=", "!=", "=") {
		textRange := p.startTextRange()
		op := p.CurrentToken().Kind
		err := p.scanner.Next()
		if err != nil {
			return nil, err
		}
		right, err := p.expression()
		if err != nil {
			return nil, err
		}
		textRange.End = p.CurrentToken().Pos
		exp := &Binop{
			Left:      &Var{Name: "?"},
			Op:        op,
			Right:     right,
			textRange: textRange,
		}
		return exp, nil
	} else {
		return p.expression()
	}
}

func (p *Parser) parseUnaryTest() (Node, error) {
	textRange := p.startTextRange()
	exp, err := p.parseUnaryTestElement()
	if err != nil {
		return nil, err
	}

	if p.CurrentToken().Expect(",") {
		elements := []Node{exp}
		for p.CurrentToken().Expect(",") {
			err = p.scanner.Next()
			if err != nil {
				return nil, err
			}

			uexp, err := p.parseUnaryTestElement()
			if err != nil {
				return nil, err
			}
			elements = append(elements, uexp)
		}
		textRange.End = p.CurrentToken().Pos
		return &MultiTests{Elements: elements, textRange: textRange}, nil
	} else {
		return exp, nil
	}
}

func (p *Parser) expression() (Node, error) {
	// Depth guard: every nested construct (parenthesised sub-expr, index, funcall arg, array/map element,
	// if/some/every body, range bound) funnels through expression(), so guarding it here bounds them all.
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer p.leave()
	return p.inOp()
}

type astFunc func() (Node, error)

func (p *Parser) binop(ops []string, subfunc astFunc) (Node, error) {
	left, err := subfunc()
	if err != nil {
		return nil, err
	}

	for p.CurrentToken().Expect(ops...) {
		op := p.CurrentToken().Kind
		err = p.scanner.Next()
		if err != nil {
			return nil, err
		}

		right, err := subfunc()
		if err != nil {
			return nil, err
		}
		textRange := TextRange{Start: left.TextRange().Start}
		textRange.End = p.CurrentToken().Pos
		left = &Binop{Op: op, Left: left, Right: right, textRange: textRange}
	}
	return left, nil
}

func (p *Parser) binopKeywords(ops []string, subfunc astFunc) (Node, error) {
	left, err := subfunc()
	if err != nil {
		return nil, err
	}

	for p.CurrentToken().ExpectKeywords(ops...) {
		op := p.CurrentToken().Value
		err = p.scanner.Next()
		if err != nil {
			return nil, err
		}

		right, err := subfunc()
		if err != nil {
			return nil, err
		}
		textRange := TextRange{Start: left.TextRange().Start}
		textRange.End = p.CurrentToken().Pos

		left = &Binop{Op: op, Left: left, Right: right, textRange: textRange}
	}
	return left, nil
}

// pase chains
func (p *Parser) inOp() (Node, error) {
	return p.binopKeywords(
		[]string{"in"},
		p.logicOrOp,
	)
}

func (p *Parser) logicOrOp() (Node, error) {
	return p.binopKeywords(
		[]string{"or"},
		p.logicAndOp,
	)
}

func (p *Parser) logicAndOp() (Node, error) {
	return p.binopKeywords(
		[]string{"and"},
		p.compareOp,
	)
}

func (p *Parser) compareOp() (Node, error) {
	return p.binop(
		[]string{">", ">=", "<", "<=", "!=", "="},
		p.addOrSubOp,
	)
}

func (p *Parser) addOrSubOp() (Node, error) {
	return p.binop(
		[]string{"+", "-"},
		p.mulOrDivOp,
	)
}

func (p *Parser) mulOrDivOp() (Node, error) {
	return p.binop(
		[]string{"*", "/", "%"},
		p.unaryOp,
	)
}

// unaryOp handles a prefix '-' (and a no-op prefix '+') on an arbitrary operand. The scanner already
// folds `-<digits>` into a negative literal in unary position, so this fires for the remaining cases:
// negating a variable/expression (`-a`, `-(a+1)`, `3 * -x`) and a '-' separated from its digits by a
// space (`- 3`). Unary minus is desugared to `0 - operand` using the existing Binop node, so no new AST
// node or compiler/SMT/units lowering is required, and exact-decimal arithmetic is preserved.
func (p *Parser) unaryOp() (Node, error) {
	switch p.CurrentToken().Kind {
	case "-":
		textRange := p.startTextRange()
		if err := p.scanner.Next(); err != nil {
			return nil, err
		}
		operand, err := p.unaryOp() // allow chained unary, e.g. `- -a`
		if err != nil {
			return nil, err
		}
		textRange.End = p.CurrentToken().Pos
		zero := &NumberNode{Value: "0", textRange: textRange}
		return &Binop{Op: "-", Left: zero, Right: operand, textRange: textRange}, nil
	case "+":
		if err := p.scanner.Next(); err != nil { // unary plus: a no-op
			return nil, err
		}
		return p.unaryOp()
	default:
		return p.parseFuncallOrIndexOrDot()
	}
}

func (p *Parser) parseFuncallOrIndexOrDot() (Node, error) {
	exp, err := p.singleElement()
	if err != nil {
		return nil, err
	}
	for {
		switch p.CurrentToken().Kind {
		case "(":
			nexp, err := p.parseFuncallRest(exp)
			if err != nil {
				return nil, err
			}
			exp = nexp
		case "[":
			nexp, err := p.parseIndexRest(exp)
			if err != nil {
				return nil, err
			}
			exp = nexp
		case ".":
			nexp, err := p.parseDotRest(exp)
			if err != nil {
				return nil, err
			}
			exp = nexp
		default:
			return exp, nil
		}
	}
}

func (p *Parser) parseFunccallArg() (FunCallArg, error) {
	arg, err := p.expression()
	if err != nil {
		return FunCallArg{}, err
	}

	if p.CurrentToken().Expect(":") { // kwargs
		if varArg, ok := arg.(*Var); ok {
			err = p.scanner.Next()
			if err != nil {
				return FunCallArg{}, err
			}
			argValue, err := p.expression()
			if err != nil {
				return FunCallArg{}, err
			}
			return FunCallArg{Name: varArg.Name, Arg: argValue}, nil
		} else {
			return FunCallArg{}, p.Unexpected("var")
		}
	} else {
		return FunCallArg{Name: "", Arg: arg}, nil
	}
}

func (p *Parser) parseFuncallRest(funExpr Node) (Node, error) {
	err := p.scanner.Next()
	if err != nil {
		return nil, err
	}
	// parse function arguments
	var args []FunCallArg = nil
	keywordArgs := false
	for !p.CurrentToken().Expect(")") {
		arg, err := p.parseFunccallArg()
		if err != nil {
			return nil, err
		}
		if !keywordArgs && arg.Name != "" {
			keywordArgs = true
		}
		if len(args) > 0 {
			if arg.Name != "" && args[0].Name == "" {
				return nil, p.Unexpected("non var")
			}
			if arg.Name == "" && args[0].Name != "" {
				return nil, p.Unexpected("var")
			}
		}
		args = append(args, arg)
		if p.CurrentToken().Expect(",") {
			err = p.scanner.Next()
			if err != nil {
				return nil, err
			}
		} else if !p.CurrentToken().Expect(")") {
			return nil, p.Unexpected(",", ")")
		}
	}

	if p.CurrentToken().Expect(")") {
		err = p.scanner.Next()
		if err != nil {
			return nil, err
		}
	}

	textRange := TextRange{Start: funExpr.TextRange().Start, End: p.CurrentToken().Pos}
	return &FunCall{
		FunRef:      funExpr,
		Args:        args,
		keywordArgs: keywordArgs,
		textRange:   textRange,
	}, nil
}

func (p *Parser) parseIndexRest(exp Node) (Node, error) {
	err := p.scanner.Next()
	if err != nil {
		return nil, err
	}

	// parse index arguments
	at, err := p.expression()
	if err != nil {
		return nil, err
	}
	if !p.CurrentToken().Expect("]") {
		return nil, p.Unexpected("]")
	}

	err = p.scanner.Next()
	if err != nil {
		return nil, err
	}
	textRange := TextRange{Start: exp.TextRange().Start, End: p.CurrentToken().Pos}

	return &Binop{Left: exp, Op: "[]", Right: at, textRange: textRange}, nil
}

func (p *Parser) parseDotRest(exp Node) (Node, error) {
	err := p.scanner.Next()
	if err != nil {
		return nil, err
	}
	// parse index arguments
	attr, err := p.parseName()
	if err != nil {
		return nil, err
	}
	textRange := TextRange{Start: exp.TextRange().Start, End: p.CurrentToken().Pos}
	return &DotOp{Left: exp, Attr: attr, textRange: textRange}, nil
}

func (p *Parser) singleElement() (Node, error) {
	curr := p.CurrentToken()
	switch curr.Kind {
	case TokenName:
		return p.parseVar()
	// case TokenFuncall:
	// 	return p.parseFuncall()
	case TokenNumber:
		return p.parseNumberNode()
	case TokenString:
		return p.parseStringNode()
	case TokenTemporal:
		return p.parseTemporalNode()
	case "(":
		return p.parseBracketOrRange()
	case "[":
		return p.parseRangeOrArray()
	case "{":
		return p.parseMapNode()
	case "?":
		// feelc fork — upstream DoS fix: upstream returned Var{"?"} WITHOUT consuming the token,
		// so an explicit `?` in an expression (e.g. a BKM body `? + x`) made `Parse` loop
		// forever (unbounded growth → OOM). We consume the token like all other leaf cases.
		// The implicit `?` of cells (`< 580`) goes through parseUnaryTestElement and is unaffected.
		textRange := p.startTextRange()
		if err := p.scanner.Next(); err != nil {
			return nil, err
		}
		textRange.End = p.CurrentToken().Pos
		return &Var{Name: "?", textRange: textRange}, nil
	case TokenKeyword:
		switch curr.Value {
		case "true":
			return p.parseBool()
		case "false":
			return p.parseBool()
		case "null":
			return p.parseNull()
		case "if":
			return p.parseIfExpression()
		case "for":
			return p.parseForExpr()
		case "function":
			return p.parseFunDef()
		case "some":
			return p.parseSomeOrEvery()
		case "every":
			return p.parseSomeOrEvery()
		default:
			//return nil, p.Unexpected("keywords")
			// unexpected keywords can be part of names
			return p.parseVar()
		}
	default:
		return nil, p.Unexpected("name", "number", "string", "(", "[", "keyword")
	}
}

func (p *Parser) parseVar() (Node, error) {
	textRange := p.startTextRange()
	name, err := p.parseName(afterName...)
	if err != nil {
		return nil, err
	}
	textRange.End = p.CurrentToken().Pos
	return &Var{Name: name, textRange: textRange}, nil
}

func (p *Parser) parseBool() (Node, error) {
	textRange := p.startTextRange()
	v := p.CurrentToken().Value
	err := p.scanner.Next()
	if err != nil {
		return nil, err
	}
	textRange.End = p.CurrentToken().Pos
	switch v {
	case "true":
		return &BoolNode{Value: true, textRange: textRange}, nil
	case "false":
		return &BoolNode{Value: false, textRange: textRange}, nil
	default:
		return nil, p.Unexpected("true", "false")
	}
}

func (p *Parser) parseNull() (Node, error) {
	textRange := p.startTextRange()
	err := p.scanner.Next()
	if err != nil {
		return nil, err
	}
	textRange.End = p.CurrentToken().Pos
	return &NullNode{textRange: textRange}, nil
}

func containsKeywords(keywords []string, kw string) bool {
	for _, stopKw := range keywords {
		if stopKw == kw {
			return true
		}
	}
	return false
}

func (p *Parser) parseName(stopKeywords ...string) (string, error) {
	names := make([]string, 0)

	for p.CurrentToken().Expect(TokenName, TokenKeyword) {
		if p.CurrentToken().Kind == "name" {
			names = append(names, p.CurrentToken().Value)
			err := p.scanner.Next()
			if err != nil {
				return "", err
			}
		} else if p.CurrentToken().Kind == TokenKeyword {
			// keyworlds
			//if p.CurrentToken()
			kwVal := p.CurrentToken().Value
			if len(names) > 0 && containsKeywords(stopKeywords, kwVal) && !p.inDeclaredName(names) {
				break
			} else {
				names = append(names, kwVal)
				err := p.scanner.Next()
				if err != nil {
					return "", err
				}
			}
		} else {
			break
		}
	}
	if len(names) <= 0 {
		return "", p.Unexpected(TokenName)
	}
	return strings.Join(names, " "), nil
}

// inDeclaredName reports whether the words read so far and the tokens that follow make one of p.names.
func (p *Parser) inDeclaredName(words []string) bool {
	text := strings.Join(words, " ")
	if _, ok := p.names[text]; !ok {
		return false
	}
	for ahead := *p.scanner; ; {
		text += " " + ahead.Current().Value
		if whole, ok := p.names[text]; whole || !ok {
			return whole
		}
		if ahead.Next() != nil {
			return false
		}
	}
}

func (p *Parser) parseBracketOrRange() (Node, error) {
	textRange := p.startTextRange()
	err := p.scanner.Next()
	if err != nil {
		return nil, err
	}
	c, err := p.expression()
	if err != nil {
		return nil, err
	}
	if p.CurrentToken().Kind == ".." {
		err = p.scanner.Next()
		if err != nil {
			return nil, err
		}
		d, err := p.expression()
		if err != nil {
			return nil, err
		}

		if p.CurrentToken().Kind == ")" {
			err = p.scanner.Next()
			if err != nil {
				return nil, err
			}
			textRange.End = p.CurrentToken().Pos
			return &RangeNode{StartOpen: true, Start: c, EndOpen: true, End: d, textRange: textRange}, nil
		} else if p.CurrentToken().Kind == "]" {
			err = p.scanner.Next()
			if err != nil {
				return nil, err
			}
			textRange.End = p.CurrentToken().Pos
			return &RangeNode{StartOpen: true, Start: c, EndOpen: false, End: d, textRange: textRange}, nil
		}
		return nil, p.Unexpected(")", "]")
	} else if p.CurrentToken().Expect(")") {
		err = p.scanner.Next()
		if err != nil {
			return nil, err
		}
	} else {
		return nil, p.Unexpected(")")
	}
	return c, nil
}

func (p *Parser) parseRangeOrArray() (Node, error) {
	rng := p.startTextRange()
	prefixKind := p.CurrentToken().Kind // prefixKind is '['
	err := p.scanner.Next()
	if err != nil {
		return nil, err
	}
	if p.CurrentToken().Expect("]") {
		err = p.scanner.Next()
		if err != nil {
			return nil, err
		}
		// empty array
		return &ArrayNode{}, nil
	}
	c, err := p.expression()
	if err != nil {
		return nil, err
	}

	if p.CurrentToken().Expect(",", "]") {
		return p.parseArrayGivenFirst(prefixKind, c)
	}

	if !p.CurrentToken().Expect("..") {
		return nil, p.Unexpected("..")
	}
	err = p.scanner.Next()
	if err != nil {
		return nil, err
	}
	d, err := p.expression()
	if err != nil {
		return nil, err
	}

	startOpen := prefixKind == "("
	if p.CurrentToken().Kind == ")" {
		err = p.scanner.Next()
		if err != nil {
			return nil, err
		}
		rng.End = p.CurrentToken().Pos
		return &RangeNode{StartOpen: startOpen, Start: c, EndOpen: true, End: d, textRange: rng}, nil
	} else if p.CurrentToken().Kind == "]" {
		err = p.scanner.Next()
		if err != nil {
			return nil, err
		}
		rng.End = p.CurrentToken().Pos
		return &RangeNode{StartOpen: startOpen, Start: c, EndOpen: false, End: d, textRange: rng}, nil
	}
	return nil, p.Unexpected(")", "]")
}

func (p *Parser) parseArrayGivenFirst(prefixKind string, firstElem Node) (Node, error) {
	rng := p.startTextRange()
	elements := []Node{firstElem}
	for p.CurrentToken().Expect(",") {
		err := p.scanner.Next()
		if err != nil {
			return nil, err
		}
		elem, err := p.expression()
		if err != nil {
			return nil, err
		}
		elements = append(elements, elem)
	}
	if !p.CurrentToken().Expect("]") {
		return nil, p.Unexpected("]")
	}
	err := p.scanner.Next()
	if err != nil {
		return nil, err
	}
	rng.End = p.CurrentToken().Pos
	return &ArrayNode{Elements: elements, textRange: rng}, nil
}

func (p *Parser) parseNumberNode() (Node, error) {
	rng := p.startTextRange()
	v := p.CurrentToken().Value
	err := p.scanner.Next()
	if err != nil {
		return nil, err
	}
	rng.End = p.CurrentToken().Pos
	return &NumberNode{Value: v, textRange: rng}, nil
}

func (p *Parser) parseStringNode() (Node, error) {
	rng := p.startTextRange()
	v := p.CurrentToken().Value
	err := p.scanner.Next()
	if err != nil {
		return nil, err
	}
	rng.End = p.CurrentToken().Pos
	return &StringNode{Value: v, textRange: rng}, nil
}

func (p *Parser) parseMapKey() (string, error) {
	switch p.CurrentToken().Kind {
	case TokenName:
		return p.parseName()
	case TokenString:
		node, err := p.parseStringNode()
		if err != nil {
			return "", err
		}
		return node.(*StringNode).Content(), nil
	default:
		return "", p.Unexpected(TokenName, TokenString)
	}
}

func (p *Parser) parseTemporalNode() (Node, error) {
	rng := p.startTextRange()
	v := p.CurrentToken().Value
	err := p.scanner.Next()
	if err != nil {
		return nil, err
	}
	rng.End = p.CurrentToken().Pos
	return &TemporalNode{Value: v, textRange: rng}, nil
}

func (p *Parser) parseMapNode() (Node, error) {
	rng := p.startTextRange()
	err := p.scanner.Next()
	if err != nil {
		return nil, err
	}
	var mapValues []mapItem

	for !p.CurrentToken().Expect("}") {
		key, err := p.parseMapKey()
		if err != nil {
			return nil, err
		}

		if !p.CurrentToken().Expect(":") {
			return nil, p.Unexpected(":")
		}
		err = p.scanner.Next()
		if err != nil {
			return nil, err
		}
		exp, err := p.expression()
		if err != nil {
			return nil, err
		}

		mapValues = append(mapValues, mapItem{Name: key, Value: exp})

		if p.CurrentToken().Expect(",") {
			err = p.scanner.Next()
			if err != nil {
				return nil, err
			}
		} else if !p.CurrentToken().Expect("}") {
			return nil, p.Unexpected(",", "}")
		}
	}
	if p.CurrentToken().Expect("}") {
		err = p.scanner.Next()
		if err != nil {
			return nil, err
		}
	}
	rng.End = p.CurrentToken().Pos
	return &MapNode{Values: mapValues, textRange: rng}, nil
}

func (p *Parser) parseIfExpression() (Node, error) {
	rng := p.startTextRange()
	err := p.scanner.Next()
	if err != nil {
		return nil, err
	}
	cond, err := p.expression()
	if err != nil {
		return nil, err
	}
	if !p.CurrentToken().ExpectKeywords("then") {
		return nil, p.Unexpected("then")
	}
	err = p.scanner.Next()
	if err != nil {
		return nil, err
	}

	then_branch, err := p.expression()
	if err != nil {
		return nil, err
	}
	if !p.CurrentToken().ExpectKeywords("else") {
		return nil, p.Unexpected("else")
	}
	err = p.scanner.Next()
	if err != nil {
		return nil, err
	}

	else_branch, err := p.expression()
	if err != nil {
		return nil, err
	}

	rng.End = p.CurrentToken().Pos
	return &IfExpr{Cond: cond, ThenBranch: then_branch, ElseBranch: else_branch, textRange: rng}, nil

}

func (p *Parser) parseForExpr() (Node, error) {
	// Depth guard: comma-chained `for x in a, y in b, …` recurses into parseForExpr directly (below),
	// bypassing expression(), so it needs its own guard to bound the recursion.
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer p.leave()
	rng := p.startTextRange()
	err := p.scanner.Next()
	if err != nil {
		return nil, err
	}
	varName, err := p.parseName("in", "for")

	if !p.CurrentToken().ExpectKeywords("in") {
		return nil, p.Unexpected("in")
	}
	err = p.scanner.Next()
	if err != nil {
		return nil, err
	}

	listExpr, err := p.expression()
	if err != nil {
		return nil, err
	}

	if p.CurrentToken().Expect(",") {
		returnExpr, err := p.parseForExpr()
		if err != nil {
			return nil, err
		}
		return &ForExpr{
			Varname:    varName,
			ListExpr:   listExpr,
			ReturnExpr: returnExpr,
		}, nil
	}

	if !p.CurrentToken().ExpectKeywords("return") {
		return nil, p.Unexpected("return")
	}
	err = p.scanner.Next()
	if err != nil {
		return nil, err
	}

	returnExpr, err := p.expression()
	if err != nil {
		return nil, err
	}
	rng.End = p.CurrentToken().Pos
	return &ForExpr{
		Varname:    varName,
		ListExpr:   listExpr,
		ReturnExpr: returnExpr,
		textRange:  rng,
	}, nil
}

func (p *Parser) parseSomeOrEvery() (Node, error) {
	rng := p.startTextRange()
	cmd := p.CurrentToken().Value
	err := p.scanner.Next()
	if err != nil {
		return nil, err
	}
	// parse variable name
	varName, err := p.parseName("in")
	if err != nil {
		return nil, err
	}

	if !p.CurrentToken().ExpectKeywords("in") {
		return nil, p.Unexpected("in")
	}
	err = p.scanner.Next()
	if err != nil {
		return nil, err
	}

	listExpr, err := p.expression()
	if err != nil {
		return nil, err
	}

	if !p.CurrentToken().ExpectKeywords("satisfies") {
		return nil, p.Unexpected("satisfies")
	}
	err = p.scanner.Next()
	if err != nil {
		return nil, err
	}

	filterExpr, err := p.expression()
	if err != nil {
		return nil, err
	}
	rng.End = p.CurrentToken().Pos
	if cmd == "some" {
		return &SomeExpr{
			Varname:    varName,
			ListExpr:   listExpr,
			FilterExpr: filterExpr,
			textRange:  rng,
		}, nil
	} else {
		return &EveryExpr{
			Varname:    varName,
			ListExpr:   listExpr,
			FilterExpr: filterExpr,
			textRange:  rng,
		}, nil
	}

}

func (p *Parser) parseFunDef() (Node, error) {
	rng := p.startTextRange()
	err := p.scanner.Next()
	if err != nil {
		return nil, err
	}

	if !p.CurrentToken().Expect("(") {
		return nil, p.Unexpected("(")
	}
	err = p.scanner.Next()
	if err != nil {
		return nil, err
	}

	// parse var list
	var args []string
	for !p.CurrentToken().Expect(")") {
		argName, err := p.parseName()
		if err != nil {
			return nil, err
		}

		args = append(args, argName)

		if p.CurrentToken().Expect(",") {
			err = p.scanner.Next()
			if err != nil {
				return nil, err
			}
		} else if !p.CurrentToken().Expect(")") {
			return nil, p.Unexpected(")", ",")
		}
	}
	if isdup, name := hasDupName(args); isdup {
		return nil, errors.New(fmt.Sprintf("function arg name '%s' duplicates", name))
	}

	if p.CurrentToken().Expect(")") {
		err = p.scanner.Next()
		if err != nil {
			return nil, err
		}
	}

	exp, err := p.expression()
	if err != nil {
		return nil, err
	}
	rng.End = p.CurrentToken().Pos
	return &FunDef{
		Args:      args,
		Body:      exp,
		textRange: rng,
	}, nil
}
