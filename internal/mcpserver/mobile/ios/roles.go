package ios

import "github.com/masterkeysrd/tasksmith/internal/mcpserver/mobile/driver"

func roleNode(role, subrole int) *driver.Node {
	roles := [...]string{
		1:  "application",
		2:  "button",
		3:  "checkbox",
		4:  "element",
		5:  "group",
		6:  "heading",
		7:  "image",
		8:  "link",
		9:  "radio",
		10: "scrollview",
		11: "scrollbar",
		12: "tabgroup",
		13: "slider",
		14: "text",
		15: "textbox",
		16: "webview",
		17: "textarea",
		18: "splitter",
		19: "combobox",
		20: "sheet",
		21: "grid",
	}
	subroles := [...]string{1: "searchbox", 2: "tab", 3: "switch", 4: "map", 5: "password", 6: "mapitem"}

	node := &driver.Node{Role: "group"}
	if subrole > 0 && subrole < len(subroles) {
		node.Role = subroles[subrole]
	} else if role > 0 && role < len(roles) {
		node.Role = roles[role]
	}

	node.Password = node.Role == "password"
	switch node.Role {
	case "button", "checkbox", "link", "radio", "scrollview", "scrollbar", "slider", "textbox", "textarea", "splitter",
		"combobox", "searchbox", "tab", "switch", "password", "mapitem":
		node.Interactive = true
	}

	return node
}
