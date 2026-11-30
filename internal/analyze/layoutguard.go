package analyze

import (
	"cmp"
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"slices"
	"strings"

	"golang.org/x/tools/go/types/typeutil"
)

// A Layout function that turns visitors away by their session guards nothing below it. The Loads
// of a page run at the same time as the Layout functions of its chain, and the answer carries the
// data of each one that succeeded, also when a Layout refused: in the boot data of the error page
// and in the answer of a data request. A link click below the Layout asks only for the data the
// browser does not have yet, and the server then runs the Loads below without the Layout. So the
// build reports such a Layout with every Load below it that runs no check of its own.
//
// A Layout is reported when its function, or a function of the module it passes the Ctx to and
// whose error it keeps, returns a refusal on a path that depends on the session: tifa.Redirect,
// tifa.ErrNotFound, or a tifa.Error with a constant 4xx status, written there or returned by a
// function of the module it calls. "Depends on the session" means inside an if, a switch or a loop
// on tifa.Session, a variable set from it, or a function of the module that reads it, or after such
// a branch that returns. A refusal only signed-in visitors meet, such as one that sends them away
// from a sign-up page, does not count: what a visitor who is not signed in reads from the session
// is taken as its zero value (see sessionScan.guest). A Load below it (of a page, or the Layout function of a Layout
// below) runs its own check when it reads tifa.Session, passes that Layout to tifa.Use, directly or
// through Layouts that do, or uses a Layout that reads the session. A Load that passes the Ctx to
// code the build cannot read, an interface method or a function value say, is left alone, and so
// is every Layout of an app whose OnRequest reads the session, which may be where it checks access.

// checkLayoutGuards reports the Layouts that turn visitors away by their session while Loads below
// them do not check.
func (a *analyzer) checkLayoutGuards(routes []*route, layouts []*layout) {
	g := &guards{a: a, reads: map[string]bool{}, refusals: map[string]bool{}, gates: map[string]*gate{}}
	if a.hooksPk != nil {
		if fn, ok := a.hooksPk.Types.Scope().Lookup("OnRequest").(*types.Func); ok {
			if g.readsSession(fn.FullName()) {
				return
			}
		}
	}
	byPkg := map[string]*layout{}
	for _, l := range layouts {
		if l.Package != "" && l.Load != nil {
			byPkg[l.Package] = l
		}
	}
	for _, l := range layouts {
		if l.Load == nil || l.Package == "" {
			continue
		}
		gate := g.gateOf(l.Package + ".Layout")
		if gate == nil {
			continue
		}
		type below struct{ dir, what string }
		var open []below
		for _, r := range routes {
			if r.Page && r.Load != nil && wraps(layouts, l, r.Dir) && !g.checks(r.Load, l, byPkg) {
				open = append(open, below{r.Dir, "Load"})
			}
		}
		for _, m := range layouts {
			if m != l && m.Load != nil && m.Package != "" && wraps(layouts, l, m.Dir) && !g.checks(m.Load, l, byPkg) {
				open = append(open, below{m.Dir, "Layout"})
			}
		}
		if len(open) == 0 {
			continue
		}
		// In the order of the tree, a Layout before the page of its folder.
		slices.SortFunc(open, func(x, y below) int { return cmp.Or(strings.Compare(x.dir, y.dir), strings.Compare(x.what, y.what)) })
		list := make([]string, len(open))
		for i, b := range open {
			list[i] = b.dir + "/route.go (" + b.what + ")"
		}
		src := a.funcs[l.Package+".Layout"]
		name := src.pkg.Name
		var fix string
		switch {
		case gate.via != "" && l.Load.Input == "":
			fix = fmt.Sprintf("Check in each of them too, with %s(c) or tifa.Use(c, %s.Layout) at the top", gate.via, name)
		case gate.via != "":
			fix = fmt.Sprintf("Check in each of them too, with %s(c) at the top", gate.via)
		case l.Load.Input == "":
			fix = fmt.Sprintf("Check in each of them too, with tifa.Use(c, %s.Layout) at the top", name)
		default:
			fix = "A Layout with query parameters cannot be passed to tifa.Use, so check the session in each of them too"
		}
		a.errorAtDoc(docLayoutGuard, src.decl.Name.Pos(), "Layout turns visitors away by their session, which does not keep them from what is below it: on a link click the Loads below run without it, and they send their data even when it refuses. %s: %s. Or check the session in OnRequest instead.", fix, strings.Join(list, ", "))
	}
}

// checks reports whether load runs a check of its own against what the Layout l refuses, or the
// build cannot tell.
func (g *guards) checks(load *Load, l *layout, byPkg map[string]*layout) bool {
	seen := map[*Load]bool{}
	var walk func(load *Load) bool
	walk = func(load *Load) bool {
		if seen[load] {
			return false
		}
		seen[load] = true
		if g.a.unseen[load] || slices.ContainsFunc(g.a.identity[load], func(r identityRead) bool { return r.what == "tifa.Session" }) {
			return true
		}
		for _, pkg := range g.a.useTargets[load] {
			if pkg == l.Package {
				return true
			}
			if used := byPkg[pkg]; used != nil && walk(used.Load) {
				return true
			}
		}
		return false
	}
	return walk(load)
}

// guards finds the functions of the module that read the session and those that turn visitors
// away by it. Each answer is kept by the full name of the function.
type guards struct {
	a        *analyzer
	reads    map[string]bool  // reads tifa.Session, itself or in a function it passes the Ctx to
	refusals map[string]bool  // returns a refusal, itself or from a function of the module it calls
	gates    map[string]*gate // returns a refusal on a path that depends on the session, nil for none
}

// gate is where a function turns visitors away by their session.
type gate struct {
	// via is the function of the module, as pkg.Func, that the function calls for it, "" when the
	// function does it in its own body.
	via string
}

// readsSession reports whether the function key reads tifa.Session, in its body or in a function
// of the module it passes the Ctx to.
func (g *guards) readsSession(key string) bool {
	if done, ok := g.reads[key]; ok {
		return done
	}
	g.reads[key] = false // against recursion
	src, ok := g.a.funcs[key]
	if !ok || src.decl.Body == nil {
		return false
	}
	info := src.pkg.TypesInfo
	found := false
	ast.Inspect(src.decl.Body, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok && !found {
			found = isSessionRead(info, call) || g.callReadsSession(info, call)
		}
		return !found
	})
	g.reads[key] = found
	return found
}

// callReadsSession reports whether call passes the Ctx to a function of the module that reads the session.
func (g *guards) callReadsSession(info *types.Info, call *ast.CallExpr) bool {
	key := g.moduleCallee(info, call)
	return key != "" && callCarriesCtx(info, call) && g.readsSession(key)
}

// moduleCallee returns the full name of the function of the module that call runs, "" when it is
// not one the build can read.
func (g *guards) moduleCallee(info *types.Info, call *ast.CallExpr) string {
	fn, ok := typeutil.Callee(info, call).(*types.Func)
	if !ok || fn.Pkg() == nil || g.a.isFramework(fn.Pkg().Path()) {
		return ""
	}
	key := fn.Origin().FullName()
	if _, ok := g.a.funcs[key]; !ok {
		return ""
	}
	return key
}

// isSessionRead reports whether call is tifa.Session.
func isSessionRead(info *types.Info, call *ast.CallExpr) bool {
	id := calleeIdent(call)
	if id == nil {
		return false
	}
	fn, ok := info.Uses[id].(*types.Func)
	return ok && fn.Pkg() != nil && fn.Pkg().Path() == tifaPath && fn.Name() == "Session"
}

// returnsRefusal reports whether the function key returns a refusal, in its body or from a
// function of the module it returns the result of.
func (g *guards) returnsRefusal(key string) bool {
	if done, ok := g.refusals[key]; ok {
		return done
	}
	g.refusals[key] = false // against recursion
	src, ok := g.a.funcs[key]
	if !ok || src.decl.Body == nil {
		return false
	}
	found := false
	ast.Inspect(src.decl.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			return false // its returns are its own
		case *ast.ReturnStmt:
			found = found || slices.ContainsFunc(n.Results, func(e ast.Expr) bool { return g.isRefusal(src.pkg.TypesInfo, e) })
		}
		return !found
	})
	g.refusals[key] = found
	return found
}

// isRefusal reports whether e turns the visitor away: tifa.Redirect, tifa.ErrNotFound, a tifa.Error
// with a constant 4xx status, or a call of a function of the module that returns one of them.
func (g *guards) isRefusal(info *types.Info, e ast.Expr) bool {
	e = ast.Unparen(e)
	if u, ok := e.(*ast.UnaryExpr); ok && u.Op == token.AND {
		e = ast.Unparen(u.X)
	}
	switch e := e.(type) {
	case *ast.CallExpr:
		if id := calleeIdent(e); id != nil {
			if fn, ok := info.Uses[id].(*types.Func); ok && fn.Pkg() != nil && fn.Pkg().Path() == tifaPath {
				return fn.Name() == "Redirect"
			}
		}
		key := g.moduleCallee(info, e)
		return key != "" && g.returnsRefusal(key)
	case *ast.SelectorExpr, *ast.Ident:
		id := selectorName(e)
		v, ok := info.Uses[id].(*types.Var)
		return ok && v.Pkg() != nil && v.Pkg().Path() == tifaPath && v.Name() == "ErrNotFound"
	case *ast.CompositeLit:
		if !isNamed(info.TypeOf(e), tifaPath, "Error") {
			return false
		}
		for i, elt := range e.Elts {
			value := elt
			if kv, ok := elt.(*ast.KeyValueExpr); ok {
				if key, ok := kv.Key.(*ast.Ident); !ok || key.Name != "Status" {
					continue
				}
				value = kv.Value
			} else if i != 0 {
				continue
			}
			if tv := info.Types[value]; tv.Value != nil && tv.Value.Kind() == constant.Int {
				status, exact := constant.Int64Val(tv.Value)
				return exact && status >= 400 && status < 500
			}
			return false
		}
	}
	return false
}

// gateOf returns where the function key turns visitors away by their session, nil when it does not.
func (g *guards) gateOf(key string) *gate {
	if done, ok := g.gates[key]; ok {
		return done
	}
	g.gates[key] = nil // against recursion
	src, ok := g.a.funcs[key]
	if !ok || src.decl.Body == nil {
		return nil
	}
	s := &sessionScan{g: g, info: src.pkg.TypesInfo, tainted: map[types.Object]bool{}}
	s.taint(src.decl.Body)
	var found *gate
	if s.block(src.decl.Body.List, reach{guest: yes}) {
		found = &gate{}
	} else {
		found = g.gateCall(src.pkg.TypesInfo, src.decl.Body)
	}
	g.gates[key] = found
	return found
}

// gateCall returns the gate of a function of the module that body passes the Ctx to and whose error
// it keeps, nil when there is none.
func (g *guards) gateCall(info *types.Info, body *ast.BlockStmt) *gate {
	var found *gate
	keep := func(call *ast.CallExpr) {
		if found != nil || !callCarriesCtx(info, call) {
			return
		}
		key := g.moduleCallee(info, call)
		if key == "" || !returnsError(info, call) {
			return
		}
		if inner := g.gateOf(key); inner != nil {
			fn := typeutil.Callee(info, call).(*types.Func)
			found = &gate{via: fn.Pkg().Name() + "." + fn.Name()}
			if fn.Signature().Recv() != nil {
				found.via = "" // a method is not named for the fix
			}
		}
	}
	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.ExprStmt:
			// The results of the call are dropped, its error with them.
			if call, ok := ast.Unparen(n.X).(*ast.CallExpr); ok {
				for _, arg := range call.Args {
					ast.Inspect(arg, func(n ast.Node) bool {
						if c, ok := n.(*ast.CallExpr); ok {
							keep(c)
						}
						return found == nil
					})
				}
				return false
			}
		case *ast.AssignStmt:
			// x, _ := f(c) and _ = f(c) drop the error.
			if len(n.Rhs) == 1 {
				if id, ok := n.Lhs[len(n.Lhs)-1].(*ast.Ident); ok && id.Name == "_" {
					if call, ok := ast.Unparen(n.Rhs[0]).(*ast.CallExpr); ok {
						for _, arg := range call.Args {
							ast.Inspect(arg, func(n ast.Node) bool {
								if c, ok := n.(*ast.CallExpr); ok {
									keep(c)
								}
								return found == nil
							})
						}
						return false
					}
				}
			}
		case *ast.CallExpr:
			keep(n)
		}
		return found == nil
	})
	return found
}

// returnsError reports whether the last result of call is an error.
func returnsError(info *types.Info, call *ast.CallExpr) bool {
	var last types.Type
	switch t := info.TypeOf(call).(type) {
	case *types.Tuple:
		if t.Len() > 0 {
			last = t.At(t.Len() - 1).Type()
		}
	default:
		last = t
	}
	return isError(last)
}

// sessionScan looks for a refusal on a path of one function body that depends on the session.
type sessionScan struct {
	g       *guards
	info    *types.Info
	tainted map[types.Object]bool // the variables set from the session
}

// taint finds the variables of body whose value comes from the session, in assignments, var
// declarations and range clauses, until no more are found.
func (s *sessionScan) taint(body *ast.BlockStmt) {
	for changed := true; changed; {
		changed = false
		mark := func(e ast.Expr) {
			if id, ok := ast.Unparen(e).(*ast.Ident); ok && id.Name != "_" {
				obj := s.info.Defs[id]
				if obj == nil {
					obj = s.info.Uses[id]
				}
				if obj != nil && !s.tainted[obj] {
					s.tainted[obj] = true
					changed = true
				}
			}
		}
		ast.Inspect(body, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.AssignStmt:
				if len(n.Lhs) == len(n.Rhs) {
					for i, r := range n.Rhs {
						if s.mentions(r) {
							mark(n.Lhs[i])
						}
					}
				} else if len(n.Rhs) == 1 && s.mentions(n.Rhs[0]) {
					for _, l := range n.Lhs {
						mark(l)
					}
				}
			case *ast.ValueSpec:
				if len(n.Names) == len(n.Values) {
					for i, v := range n.Values {
						if s.mentions(v) {
							mark(n.Names[i])
						}
					}
				} else if len(n.Values) == 1 && s.mentions(n.Values[0]) {
					for _, name := range n.Names {
						mark(name)
					}
				}
			case *ast.RangeStmt:
				if s.mentions(n.X) {
					if n.Key != nil {
						mark(n.Key)
					}
					if n.Value != nil {
						mark(n.Value)
					}
				}
			}
			return true
		})
	}
}

// mentions reports whether e reads the session: tifa.Session, a variable set from it, or a function
// of the module that reads it and gets the Ctx.
func (s *sessionScan) mentions(e ast.Expr) bool {
	if e == nil {
		return false
	}
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.Ident:
			if obj := s.info.Uses[n]; obj != nil && s.tainted[obj] {
				found = true
			}
		case *ast.CallExpr:
			if isSessionRead(s.info, n) || s.g.callReadsSession(s.info, n) {
				found = true
			}
		}
		return !found
	})
	return found
}

// reach is what the build knows of the way to a statement: whether it depends on the session, and
// whether a visitor who is not signed in can come that way.
type reach struct {
	onSession bool
	guest     tri
}

// tri is yes, no or maybe.
type tri int8

const (
	no    tri = -1
	maybe tri = 0
	yes   tri = 1
)

func (p reach) and(cond ast.Expr, s *sessionScan, holds bool) reach {
	g := s.guest(cond)
	if !holds {
		g = -g
	}
	return reach{onSession: p.onSession || s.mentions(cond), guest: min(p.guest, g)}
}

// guest says whether cond holds for a visitor who is not signed in. The session is nil then, and
// what the app reads from it is the zero value: a field of it, a bool function of the module that
// reads it (auth.IsAdmin(c) is false), a comparison of such a value with nil, 0, "" or false. An
// error is not taken for nil, and anything else that does not read the session may hold or not.
func (s *sessionScan) guest(cond ast.Expr) tri {
	switch e := ast.Unparen(cond).(type) {
	case *ast.UnaryExpr:
		if e.Op == token.NOT {
			return -s.guest(e.X)
		}
	case *ast.BinaryExpr:
		switch e.Op {
		case token.LAND:
			return min(s.guest(e.X), s.guest(e.Y))
		case token.LOR:
			return max(s.guest(e.X), s.guest(e.Y))
		case token.EQL, token.NEQ:
			for _, pair := range [][2]ast.Expr{{e.X, e.Y}, {e.Y, e.X}} {
				if s.isZero(pair[1]) && s.mentions(pair[0]) && !isError(s.info.TypeOf(pair[0])) {
					if e.Op == token.EQL {
						return yes
					}
					return no
				}
			}
			return maybe
		}
	}
	if t, ok := s.info.TypeOf(cond).Underlying().(*types.Basic); ok && t.Kind() == types.Bool && s.mentions(cond) {
		return no
	}
	return maybe
}

// isZero reports whether e is nil or the constant zero value of its type: 0, "" or false.
func (s *sessionScan) isZero(e ast.Expr) bool {
	tv := s.info.Types[e]
	if tv.IsNil() {
		return true
	}
	if tv.Value == nil {
		return false
	}
	switch tv.Value.Kind() {
	case constant.Bool:
		return !constant.BoolVal(tv.Value)
	case constant.String:
		return constant.StringVal(tv.Value) == ""
	case constant.Int, constant.Float:
		return constant.Sign(tv.Value) == 0
	}
	return false
}

func isError(t types.Type) bool {
	return t != nil && types.Identical(t, types.Universe.Lookup("error").Type())
}

// block reports whether the statements return a refusal on a path that depends on the session and
// that a visitor who is not signed in can take.
func (s *sessionScan) block(stmts []ast.Stmt, p reach) bool {
	for _, stmt := range stmts {
		if s.stmt(stmt, p) {
			return true
		}
		// After a branch on the session that can return, the rest runs for some visitors only.
		if s.branchesOnSession(stmt) {
			p.onSession = true
		}
		// After an if whose body returns, the rest runs when its condition does not hold.
		if n, ok := stmt.(*ast.IfStmt); ok && n.Else == nil && returns(n.Body) {
			p = p.and(n.Cond, s, false)
		}
	}
	return false
}

// returns reports whether a block ends in a return.
func returns(b *ast.BlockStmt) bool {
	if len(b.List) == 0 {
		return false
	}
	_, ok := b.List[len(b.List)-1].(*ast.ReturnStmt)
	return ok
}

func (s *sessionScan) stmt(stmt ast.Stmt, p reach) bool {
	switch n := stmt.(type) {
	case *ast.ReturnStmt:
		return p.onSession && p.guest != no && slices.ContainsFunc(n.Results, func(e ast.Expr) bool { return s.g.isRefusal(s.info, e) })
	case *ast.BlockStmt:
		return s.block(n.List, p)
	case *ast.LabeledStmt:
		return s.stmt(n.Stmt, p)
	case *ast.IfStmt:
		if s.block(n.Body.List, p.and(n.Cond, s, true)) {
			return true
		}
		return n.Else != nil && s.stmt(n.Else, p.and(n.Cond, s, false))
	case *ast.SwitchStmt:
		if n.Tag != nil && s.mentions(n.Tag) {
			p.onSession, p.guest = true, min(p.guest, maybe)
		}
		for _, clause := range n.Body.List {
			cc := clause.(*ast.CaseClause)
			q := p
			if n.Tag == nil && len(cc.List) > 0 {
				// A case of a switch without a tag holds when any of its expressions does.
				q.onSession = q.onSession || slices.ContainsFunc(cc.List, s.mentions)
				g := no
				for _, e := range cc.List {
					g = max(g, s.guest(e))
				}
				q.guest = min(q.guest, g)
			}
			if s.block(cc.Body, q) {
				return true
			}
		}
	case *ast.TypeSwitchStmt:
		for _, clause := range n.Body.List {
			if s.block(clause.(*ast.CaseClause).Body, p) {
				return true
			}
		}
	case *ast.ForStmt:
		if n.Cond != nil && s.mentions(n.Cond) {
			p.onSession = true
		}
		return s.block(n.Body.List, p)
	case *ast.RangeStmt:
		if s.mentions(n.X) {
			p.onSession = true
		}
		return s.block(n.Body.List, p)
	}
	return false
}

// branchesOnSession reports whether stmt is an if, a switch or a loop on the session with a
// return inside.
func (s *sessionScan) branchesOnSession(stmt ast.Stmt) bool {
	var on bool
	switch n := stmt.(type) {
	case *ast.IfStmt:
		on = s.mentions(n.Cond)
	case *ast.SwitchStmt:
		on = s.mentions(n.Tag) || slices.ContainsFunc(n.Body.List, func(c ast.Stmt) bool {
			return slices.ContainsFunc(c.(*ast.CaseClause).List, s.mentions)
		})
	case *ast.ForStmt:
		on = s.mentions(n.Cond)
	case *ast.RangeStmt:
		on = s.mentions(n.X)
	}
	if !on {
		return false
	}
	found := false
	ast.Inspect(stmt, func(n ast.Node) bool {
		switch n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.ReturnStmt:
			found = true
		}
		return !found
	})
	return found
}
