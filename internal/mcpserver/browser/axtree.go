package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

const textLimit = 50000
const notice = "\n[truncated]"

type axValue struct{ Value any }

func (v axValue) String() string {
	if v.Value == nil {
		return ""
	}

	return fmt.Sprint(v.Value)
}

type node struct {
	NodeID                         string
	BackendDOMNodeID               int
	Ignored                        bool
	Role, Name, Value, Description axValue
	ChildIDs                       []string
	Properties                     []struct {
		Name  string
		Value axValue
	}
}

type reference struct {
	generation uint64
	backend    int
	role, name string
}

func stale(ref string) error {
	return fmt.Errorf("stale ref %q; call read_page or find to refresh", ref)
}

func (p *page) resolve(ref string) (reference, error) {
	r, ok := p.refs[ref]
	if !ok || r.generation != p.generation.Load() {
		return reference{}, stale(ref)
	}

	return r, nil
}

func (n *node) show(filter string) bool {
	if n.Ignored {
		return false
	}

	role := strings.ToLower(n.Role.String())
	switch role {
	case "none", "inlinetextbox", "linebreak", "presentation":
		return false
	case "generic", "group", "section":
		if n.Name.String() == "" && filter != "all" {
			return false
		}
	}

	for _, prop := range n.Properties {
		if filter != "all" && prop.Name == "hidden" && prop.Value.Value == true {
			return false
		}

		if filter == "interactive" && prop.Name == "focusable" && prop.Value.Value == true {
			return true
		}
	}

	if filter != "interactive" {
		return true
	}

	switch role {
	case "button", "link", "textbox", "searchbox", "checkbox", "radio", "option", "combobox", "slider", "switch",
		"menuitem", "menuitemcheckbox", "menuitemradio", "tab", "listbox", "spinbutton", "treeitem", "password":
		return true
	}

	return false
}

func (n *node) matches(tokens []string) bool {
	fields := strings.ToLower(fmt.Sprint(n.Role, " ", n.Name, " ", n.Description, " ", n.Value))
	for _, word := range tokens {
		if !strings.Contains(fields, word) {
			return false
		}
	}

	return true
}

func (n *node) line(ref string, indent int) string {
	var b strings.Builder
	b.WriteString(strings.Repeat("  ", indent))

	if ref != "" {
		fmt.Fprintf(&b, "[%s] ", ref)
	}

	fmt.Fprintf(&b, "%s %q", n.Role, n.Name.String())

	if v := n.Value.String(); v != "" && !strings.EqualFold(n.Role.String(), "password") {
		fmt.Fprintf(&b, " value=%q", v)
	}

	for _, prop := range n.Properties {
		switch prop.Name {
		case "checked", "selected", "expanded", "pressed", "disabled", "focused", "required", "readonly", "level":
			fmt.Fprintf(&b, " %s=%s", prop.Name, prop.Value)
		}
	}

	return b.String() + "\n"
}

func capped(s string) string {
	if utf8.RuneCountInString(s) <= textLimit {
		return s
	}

	return string([]rune(s)[:textLimit-len(notice)]) + notice
}

func (p *page) tree(ctx context.Context, filter, scope, query string, depth int) (string, error) {
	var backend int

	if scope != "" {
		r, err := p.resolve(scope)
		if err != nil {
			return "", err
		}
		backend = r.backend
	} else {
		p.generation.Add(1)
		p.refs = make(map[string]reference)
	}

	generation := p.generation.Load()

	var result struct{ Nodes []node }
	if err := p.call(ctx, "Accessibility.getFullAXTree", nil, &result); err != nil {
		return "", err
	}

	index := make(map[string]*node, len(result.Nodes))
	var root *node

	for i := range result.Nodes {
		n := &result.Nodes[i]

		index[n.NodeID] = n
		if (backend == 0 && i == 0) || (backend != 0 && n.BackendDOMNodeID == backend) {
			root = n
		}
	}

	if root == nil && scope != "" {
		return "", stale(scope)
	}

	tokens := strings.Fields(strings.ToLower(query))
	var b strings.Builder
	count, chars := 0, 0

	var visit func(*node, int, int)
	visit = func(n *node, d, visibleDepth int) {
		if n == nil || d > depth || chars > textLimit || (query != "" && count >= 20) {
			return
		}
		delete(index, n.NodeID)

		nextVisible := visibleDepth

		if n.show(filter) && (query == "" || (n.BackendDOMNodeID != 0 && n.matches(tokens))) {
			ref := ""
			if n.BackendDOMNodeID != 0 {
				ref = fmt.Sprintf("e%d", p.owner.nextRef.Add(1))
				p.refs[ref] = reference{
					generation: generation,
					backend:    n.BackendDOMNodeID,
					role:       n.Role.String(),
					name:       n.Name.String(),
				}
			}

			indent := visibleDepth
			if query != "" {
				indent = 0
			}

			line := n.line(ref, indent)
			chars += utf8.RuneCountInString(line)
			b.WriteString(line)
			count++
			nextVisible = visibleDepth + 1
		}

		for _, id := range n.ChildIDs {
			visit(index[id], d+1, nextVisible)
		}
	}
	visit(root, 0, 0)

	if p.generation.Load() != generation {
		return "", errors.New("page changed; call read_page or find to refresh")
	}

	return capped(strings.TrimSuffix(b.String(), "\n")), nil
}

func (p *page) evaluate(ctx context.Context, expression string) (remoteValue, error) {
	var out struct {
		Result           remoteValue
		ExceptionDetails *struct {
			Text      string
			Exception remoteValue
		}
	}

	args := params{
		"expression":    expression,
		"returnByValue": true,
		"awaitPromise":  true,
	}
	if err := p.call(ctx, "Runtime.evaluate", args, &out); err != nil {
		return remoteValue{}, err
	}

	if ex := out.ExceptionDetails; ex != nil {
		return remoteValue{}, fmt.Errorf("%s: %s", ex.Text, ex.Exception.String())
	}

	return out.Result, nil
}

func (p *page) pageText(ctx context.Context) (string, error) {
	const expression = `document.querySelector('main,article,[role=main]')?.innerText || document.body?.innerText || ''`

	v, err := p.evaluate(ctx, expression)
	if err != nil {
		return "", err
	}

	lines := strings.Split(v.String(), "\n")
	for i, line := range lines {
		lines[i] = strings.Join(strings.Fields(line), " ")
	}
	lines = slices.DeleteFunc(lines, func(s string) bool { return s == "" })

	return capped(strings.Join(lines, "\n")), nil
}

func (p *page) box(ctx context.Context, ref string) ([]float64, error) {
	r, err := p.resolve(ref)
	if err != nil {
		return nil, err
	}

	var out struct {
		Model struct{ Border, Content []float64 }
	}
	if err := p.call(ctx, "DOM.getBoxModel", params{"backendNodeId": r.backend}, &out); err != nil {
		return nil, err
	}

	quad := out.Model.Border
	if len(quad) == 0 {
		quad = out.Model.Content
	}

	if len(quad) != 8 {
		return nil, fmt.Errorf("%s has no layout box", ref)
	}

	return quad, nil
}

func (p *page) capture(ctx context.Context, ref, format string, full bool) ([]byte, error) {
	args := params{"format": format}

	if ref != "" || full {
		var metrics struct {
			CSSContentSize    struct{ Width, Height float64 }
			CSSLayoutViewport struct{ PageX, PageY float64 }
		}
		if err := p.call(ctx, "Page.getLayoutMetrics", nil, &metrics); err != nil {
			return nil, err
		}

		x, y := 0.0, 0.0
		w, h := metrics.CSSContentSize.Width, metrics.CSSContentSize.Height

		if ref != "" {
			q, err := p.box(ctx, ref)
			if err != nil {
				return nil, err
			}
			x = metrics.CSSLayoutViewport.PageX + q[0]
			y = metrics.CSSLayoutViewport.PageY + q[1]
			w = q[4] - q[0]
			h = q[5] - q[1]
		}
		args["captureBeyondViewport"] = true
		args["clip"] = params{
			"x":      x,
			"y":      y,
			"width":  w,
			"height": h,
			"scale":  1,
		}
	}

	var out struct{ Data []byte }

	err := p.call(ctx, "Page.captureScreenshot", args, &out)
	if err == nil {
		p.clip, _ = args["clip"].(params)
	}

	return out.Data, err
}

func (p *page) form(ctx context.Context, ref string, value any) (string, error) {
	r, err := p.resolve(ref)
	if err != nil {
		return "", err
	}

	var resolved struct{ Object struct{ ObjectID string } }
	if err := p.call(ctx, "DOM.resolveNode", params{"backendNodeId": r.backend}, &resolved); err != nil {
		return "", err
	}

	id := resolved.Object.ObjectID
	defer func() { _ = p.call(ctx, "Runtime.releaseObject", params{"objectId": id}, nil) }()

	const update = `function(v){
 if(this.type==='file') throw Error('Use upload_file');
 if(Array.isArray(v)) {
 for(const option of this.options) option.selected=v.includes(option.value);
 } else if(typeof v==='boolean') this.checked=v;
 else this.value=String(v);
 for(const name of ['input','change']) this.dispatchEvent(new Event(name,{bubbles:true}));
 if(this.type==='password') return '[redacted]';
 if(Array.isArray(v)) return Array.from(this.selectedOptions,o=>o.value);
 return typeof v==='boolean'?this.checked:this.value;
 }`
	var out struct {
		Result           remoteValue
		ExceptionDetails json.RawMessage
	}

	args := params{
		"objectId":            id,
		"functionDeclaration": update,
		"arguments":           []params{{"value": value}},
		"returnByValue":       true,
	}
	if err := p.call(ctx, "Runtime.callFunctionOn", args, &out); err != nil {
		return "", err
	}

	if out.ExceptionDetails != nil {
		return "", errors.New("unable to update control")
	}

	return ref + " = " + out.Result.String(), nil
}
