package common

import "github.com/tidwall/gjson"

// Gemini groups multiple declarations inside one tool entry. Other protocols
// count each member of tools as one declaration.
func ToolDeclarationCount(tools gjson.Result) int {
	count := 0
	tools.ForEach(func(_, tool gjson.Result) bool {
		declarations := tool.Get("functionDeclarations")
		if !declarations.Exists() {
			declarations = tool.Get("function_declarations")
		}
		if declarations.IsArray() {
			count += int(declarations.Get("#").Int())
		} else {
			count++
		}
		return true
	})
	return count
}
