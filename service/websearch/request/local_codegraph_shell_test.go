package request

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestShellOutlineReadsOnlyDefinitions(t *testing.T) {
	const preamble = "#!/usr/bin/env bash\n# 脚本\n" +
		"read -rd '' config <<'END'\nexample() {\n}\nEND\n"
	const outer = `select_item() {
    item=${item#prefix}
    item=${item##* }
    size=${#item} # }
    body=${item:-${fallback:-a b}}
    echo \{ \# "}" '${not_code}'
    nested() { echo ignored; }
    test -n "$item" && {
        printf '%s' "$item"
    }
    for ((index = 0; index < ${#items[@]}; index++)) {
        echo "${items[index]}"
    }
    echo final
}
`
	const last = "function finish\n{\n    echo done\n}\n"
	source := preamble + outer + "\n" + last
	page := localPage{Language: "shell", Content: source, Outline: localOutlineCode}
	entries := localCodeOutline(page, source).Entries
	require.Len(t, entries, 2)
	for index, name := range []string{"select_item", "finish"} {
		entry := entries[index]
		require.Equal(t, "function", entry.Kind)
		require.Equal(t, name, entry.Name)
		require.Equal(t, []string{outer, last}[index],
			string([]rune(source)[entry.Offset:entry.Offset+entry.Length]))
	}
}

func TestShellOutlineSkipsTextAndExpansions(t *testing.T) {
	for name, text := range map[string]string{
		"plain":        "cat <<EOF\nexample() { :; }\nEOF",
		"quoted":       "cat << \"END HERE\"\nexample() { :; }\nEND HERE",
		"tab":          "cat <<-EOF\n\texample() { :; }\n\tEOF",
		"multiple":     "cat <<ONE <<'TWO'\nexample() { :; }\nONE\nother() { :; }\nTWO",
		"quoted text":  "data='\nexample() { :; }\n'\nmore=\"\nother() { :; }\n\"",
		"substitution": "data=\"$(cat <<END\nexample() { :; }\nEND\n)\"",
		"literal":      "data='<<EOF'\necho \\} \n# <<SKIP",
		"here string":  "read item <<< value",
		"shift":        "mask=$((1 << bits))\n((mask <<= 2))",
		"nested shift": "mask=$(((1 << bits) + 1))",
		"ANSI escapes": "message=$'isn\\'t a function'",
		"word":         "echo value#literal; echo {a,b}",
	} {
		t.Run(name, func(t *testing.T) {
			source := text + "\nrun() { :; }\n"
			require.Equal(t, []localSymbol{{
				Kind: "function", Name: "run",
				StartLine: strings.Count(text, "\n") + 2, EndLine: strings.Count(text, "\n") + 2,
			}}, localScannedSymbols(source, "shell"))
		})
	}
}

func TestShellOutlineDistinguishesHashInWordFromComment(t *testing.T) {
	const source = "first() { echo label#value; } # {\nsecond() { :; }"
	require.Equal(t, []localSymbol{
		{Kind: "function", Name: "first", StartLine: 1, EndLine: 1},
		{Kind: "function", Name: "second", StartLine: 2, EndLine: 2},
	}, localScannedSymbols(source, "shell"))
}

func TestShellOutlineIncludesCutHeredocInItsOwner(t *testing.T) {
	const script = "function demo() {\n    cat <<'EOF'\n}\nexample() { :; }"
	require.Equal(t, []localSymbol{{
		Kind: "function", Name: "demo", StartLine: 1, EndLine: 4,
	}}, localScannedSymbols(script, "shell"))
}
