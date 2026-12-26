package script

import (
	"fmt"
	"reflect"
	"runtime"
	"runtime/metrics"
	"time"

	"go.starlark.net/lib/json"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
	"go.starlark.net/syntax"
)

// The interpreter bounds neither memory nor the time spent inside a built-in
// function. A slip such as [0] * 1000000000 would ask for 16 GB, and Go ends
// the whole program when it cannot get memory. So the operators, functions
// and methods that can make something huge out of little refuse to at the
// outset, and limitMemory stops a script that grows little by little.

// maxMemory is how much the program's memory may grow while a script runs.
// A variable so that tests can lower it.
var maxMemory uint64 = 512 << 20

// Guards that a script does not call by name. The names are not valid
// identifiers, so a script can neither use nor hide them. The other such
// guards are named after their operators.
const (
	methodName = "."
	starName   = "*args"
)

// operators maps the guarded operators to their checks.
var operators = map[syntax.Token]func(x, y starlark.Value) error{
	syntax.PLUS:       checkAdd,
	syntax.STAR:       checkMultiply,
	syntax.PERCENT:    checkPercent,
	syntax.PLUS_EQ:    checkExtend,
	syntax.STAR_EQ:    checkMultiply,
	syntax.PERCENT_EQ: checkPercent,
}

// functions maps the guarded built-in functions to their checks.
var functions = map[string]check{
	"all":       checkItems,
	"any":       checkItems,
	"bytes":     checkItems,
	"dict":      checkItems,
	"enumerate": checkItems,
	"fail":      checkText,
	"int":       checkInt,
	"list":      checkItems,
	"max":       checkItems,
	"min":       checkItems,
	"print":     checkText,
	"repr":      checkText,
	"reversed":  checkItems,
	"set":       checkItems,
	"sorted":    checkItems,
	"str":       checkText,
	"tuple":     checkItems,
	"zip":       checkZip,
}

// methods maps the guarded methods of strings, lists, dicts and sets to
// their checks.
var methods = map[string]check{
	"difference":           checkItems,
	"extend":               checkListExtend,
	"format":               checkFields,
	"intersection":         checkItems,
	"issubset":             checkItems,
	"issuperset":           checkItems,
	"join":                 checkJoin,
	"replace":              checkReplace,
	"rsplit":               checkSplit,
	"split":                checkSplit,
	"splitlines":           checkSplit,
	"symmetric_difference": checkItems,
	"union":                checkItems,
	"update":               checkItems,
}

// guard returns a version of a built-in that makes a check first.
func guard(real *starlark.Builtin, c check) *starlark.Builtin {
	b := starlark.NewBuiltin(real.Name(), func(t *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		if err := c(real.Receiver(), args, kwargs); err != nil {
			return nil, fmt.Errorf("%s: %w", real.Name(), err)
		}
		return real.CallInternal(t, args, kwargs)
	})
	if recv := real.Receiver(); recv != nil {
		return b.BindReceiver(recv)
	}
	return b
}

// guardMethod returns v, guarded if it is a method that needs it.
func guardMethod(v starlark.Value) starlark.Value {
	if b, ok := v.(*starlark.Builtin); ok && b.Receiver() != nil {
		if c, ok := methods[b.Name()]; ok {
			return guard(b, c)
		}
	}
	return v
}

// addGuards puts guarded versions of built-ins into a script's environment.
func addGuards(env starlark.StringDict) {
	hidden := func(name string, fn func(args starlark.Tuple) (starlark.Value, error)) {
		env[name] = starlark.NewBuiltin(name, func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
			return fn(args)
		})
	}
	for op, c := range operators {
		hidden(op.String(), func(args starlark.Tuple) (starlark.Value, error) {
			x, y := args[0], args[1]
			if err := c(x, y); err != nil {
				return nil, err
			}
			if isAssign(op) {
				return y, nil
			}
			return starlark.Binary(op, x, y)
		})
	}
	hidden(methodName, func(args starlark.Tuple) (starlark.Value, error) {
		return guardMethod(args[0]), nil
	})
	hidden(starName, func(args starlark.Tuple) (starlark.Value, error) {
		return args[0], checkItems(nil, args, nil)
	})

	for name, c := range functions {
		env[name] = guard(starlark.Universe[name].(*starlark.Builtin), c)
	}
	getattr := starlark.Universe["getattr"].(*starlark.Builtin)
	env["getattr"] = starlark.NewBuiltin("getattr", func(t *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		v, err := getattr.CallInternal(t, args, kwargs)
		return guardMethod(v), err
	})
	env["json"] = guardJSON()
}

// guardJSON returns the json module with its functions guarded.
func guardJSON() *starlarkstruct.Module {
	member := func(name string) *starlark.Builtin {
		return json.Module.Members[name].(*starlark.Builtin)
	}
	encode := guard(member("encode"), checkEncode)
	indent := guard(member("indent"), checkIndent)
	return &starlarkstruct.Module{Name: "json", Members: starlark.StringDict{
		"encode": encode,
		"decode": guard(member("decode"), checkDecode),
		"indent": indent,
		"encode_indent": starlark.NewBuiltin("json.encode_indent", func(t *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			text, err := encode.CallInternal(t, args, nil)
			if err != nil {
				return nil, err
			}
			return indent.CallInternal(t, starlark.Tuple{text}, kwargs)
		}),
	}}
}

// isAssign reports whether op is one of the guarded assignments such as +=.
func isAssign(op syntax.Token) bool {
	return op == syntax.PLUS_EQ || op == syntax.STAR_EQ || op == syntax.PERCENT_EQ
}

// isHidden reports whether name is that of a guard which the script knows as
// an operator.
func isHidden(name string) bool {
	for op := range operators {
		if name == op.String() {
			return true
		}
	}
	return name == starName
}

var exprType = reflect.TypeFor[syntax.Expr]()

// guardSyntax changes a syntax tree so that the operators, methods and
// argument lists in it go through their guards.
func guardSyntax(f *syntax.File) {
	guardNode(reflect.ValueOf(&f.Stmts).Elem())
}

// guardNode handles v, a node or slice of nodes held in a syntax tree, and
// everything below it.
func guardNode(v reflect.Value) {
	switch v.Kind() {
	case reflect.Slice:
		for i := range v.Len() {
			guardNode(v.Index(i))
		}
		if list, ok := v.Addr().Interface().(*[]syntax.Stmt); ok {
			*list = guardAssigns(*list)
		}
		return
	case reflect.Interface, reflect.Pointer:
		if v.IsNil() {
			return
		}
	default:
		return
	}
	n, ok := v.Interface().(syntax.Node)
	if !ok {
		return
	}
	if a, ok := n.(*syntax.AssignStmt); ok {
		if dot, ok := a.LHS.(*syntax.DotExpr); ok { // x.a is assigned to, not read
			guardNode(reflect.ValueOf(&dot.X).Elem())
			guardNode(reflect.ValueOf(&a.RHS).Elem())
			return
		}
	}
	s := reflect.ValueOf(n).Elem()
	for i := range s.NumField() {
		if s.Type().Field(i).IsExported() {
			guardNode(s.Field(i))
		}
	}
	if v.Kind() != reflect.Interface || !exprType.AssignableTo(v.Type()) {
		return
	}
	switch n := n.(type) {
	case *syntax.BinaryExpr:
		if _, ok := operators[n.Op]; ok {
			v.Set(reflect.ValueOf(guardCall(n.Op.String(), n.OpPos, n.X, n.Y)))
		}
	case *syntax.DotExpr:
		if _, ok := methods[n.Name.Name]; ok {
			v.Set(reflect.ValueOf(guardCall(methodName, n.Dot, n)))
		}
	case *syntax.CallExpr:
		for _, a := range n.Args {
			if a, ok := a.(*syntax.UnaryExpr); ok && a.Op == syntax.STAR {
				a.X = guardCall(starName, a.OpPos, a.X)
			}
		}
	}
}

func guardCall(name string, pos syntax.Position, args ...syntax.Expr) syntax.Expr {
	return &syntax.CallExpr{Fn: ident(name, pos), Lparen: pos, Args: args, Rparen: pos}
}

func ident(name string, pos syntax.Position) *syntax.Ident {
	return &syntax.Ident{Name: name, NamePos: pos}
}

// Variables that hold x and i of an assignment such as x[i] += y, or x of
// x.a += y. As with the guards, scripts cannot use the names.
const (
	heldValue = "x["
	heldIndex = "i]"
)

// guardAssigns rewrites the assignments x += y in a list of statements as
// x += check(x, y), where check returns y. An x that is itself an expression
// must not be evaluated twice, so its parts are first put into variables.
func guardAssigns(stmts []syntax.Stmt) []syntax.Stmt {
	var list []syntax.Stmt
	for _, stmt := range stmts {
		a, ok := stmt.(*syntax.AssignStmt)
		if !ok || !isAssign(a.Op) {
			list = append(list, stmt)
			continue
		}
		hold := func(name string, x *syntax.Expr) syntax.Expr {
			pos := syntax.Start(*x)
			list = append(list, &syntax.AssignStmt{Op: syntax.EQ, OpPos: a.OpPos, LHS: ident(name, pos), RHS: *x})
			*x = ident(name, pos)
			return ident(name, pos)
		}
		lhs := a.LHS
		for p, ok := lhs.(*syntax.ParenExpr); ok; p, ok = lhs.(*syntax.ParenExpr) {
			lhs = p.X
		}
		var x syntax.Expr
		switch lhs := lhs.(type) {
		case *syntax.Ident:
			x = ident(lhs.Name, lhs.NamePos)
		case *syntax.IndexExpr:
			x = &syntax.IndexExpr{X: hold(heldValue, &lhs.X), Lbrack: lhs.Lbrack, Y: hold(heldIndex, &lhs.Y), Rbrack: lhs.Rbrack}
		case *syntax.DotExpr:
			x = &syntax.DotExpr{X: hold(heldValue, &lhs.X), Dot: lhs.Dot, NamePos: lhs.NamePos, Name: ident(lhs.Name.Name, lhs.NamePos)}
		}
		if x != nil { // else an error that the resolver reports
			a.RHS = guardCall(a.Op.String(), a.OpPos, x, a.RHS)
		}
		list = append(list, a)
	}
	return list
}

// heapInUse is the memory occupied by Go objects, live or not yet collected.
func heapInUse() uint64 {
	s := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	metrics.Read(s)
	return s[0].Value.Uint64()
}

// memoryInterval is the time between two looks at the memory in use. A script
// cannot fill much in that time.
const memoryInterval = 10 * time.Millisecond

// limitMemory has a thread call stop if the program grows by more than
// maxMemory while the thread runs. The thread itself looks, at every call and
// turn of a loop, since on a busy machine a goroutine might come too late.
// Growth counts from the least memory seen, as what an earlier script left
// behind may still be there at the start.
func limitMemory(t *starlark.Thread, stop func()) {
	least, last := heapInUse(), time.Now()
	grown := func() bool {
		used := heapInUse()
		least = min(least, used)
		return used > least+maxMemory
	}
	t.SetMaxExecutionSteps(1)
	t.OnMaxSteps = func(t *starlark.Thread) {
		t.SetMaxExecutionSteps(t.ExecutionSteps() + 1)
		if time.Since(last) < memoryInterval {
			return
		}
		if grown() {
			runtime.GC() // much of it may be garbage
			if grown() {
				stop()
			}
		}
		last = time.Now()
	}
}
