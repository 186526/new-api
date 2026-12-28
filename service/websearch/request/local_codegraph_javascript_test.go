package request

import (
	"strings"
	"testing"

	"github.com/186526/new-api/service/websearch/abstract"
	"github.com/stretchr/testify/require"
)

func TestLocalJavaScriptExportFunctionRanges(t *testing.T) {
	source := `"development" === mode &&
  (function () {
    function resolve() { return 42 }
    exports.compute = function (
      { source, options = {} },
      read = () => ({ fallback: true }),
      last
    ) {
      function nested() {}
      return read(last)
    };
    module.exports.read = async function named({ item }) {
      return item;
    };
    exports.next = async value => value + 1;
    module.exports = (
      first,
      second
    ) => {
      return first + second;
    };
  })();
`
	require.Equal(t, []localSymbol{
		{Kind: "function", Name: "resolve", StartLine: 3, EndLine: 3},
		{Kind: "function", Name: "exports.compute", StartLine: 4, EndLine: 11},
		{Kind: "function", Name: "module.exports.read", StartLine: 12, EndLine: 14},
		{Kind: "function", Name: "exports.next", StartLine: 15, EndLine: 15},
		{Kind: "function", Name: "module.exports", StartLine: 16, EndLine: 21},
	}, localScannedSymbols(source, "javascript"))
}

func TestLocalJavaScriptSkipsIndirectExportsAndCallbacks(t *testing.T) {
	source := `exports.other = existing;
module.exports.default = existing;
module.exports = { version: "1" };
object.other = function () {};
exports.test === function () {};
exports.extra = wrap(() => 1);
// exports.comment = function () {}
items.map(function (item) {
  function inner() {}
  exports.bad = () => item;
});
items.map(item => {
  const hidden = 1;
});
(function () {
  function notInvoked() {}
});
(() => {
  function setup() {
    exports.internal = () => {};
  }
})();
function after() {}
`
	require.Equal(t, []localSymbol{
		{Kind: "function", Name: "setup", StartLine: 19, EndLine: 21},
		{Kind: "function", Name: "after", StartLine: 23, EndLine: 23},
	}, localScannedSymbols(source, "javascript"))
}

func TestLocalJavaScriptMasksRegexAndKeepsDivision(t *testing.T) {
	source := `function match(input) {
  const trimmed = input.replace(/[}]/g, "");
  const score = input.length / 2 / 3;
  const internal = /[/{\]]/g;
  return /\/\/[{]/.test(trimmed);
}
function divide() { return 1 / 2; } // /[}]/
function last() {}
`
	require.Equal(t, []localSymbol{
		{Kind: "function", Name: "match", StartLine: 1, EndLine: 6},
		{Kind: "function", Name: "divide", StartLine: 7, EndLine: 7},
		{Kind: "function", Name: "last", StartLine: 8, EndLine: 8},
	}, localScannedSymbols(source, "javascript"))
}

func TestLocalJavaScriptMultilineArrowsAndChainedCalls(t *testing.T) {
	source := `module.exports.fetch = async(
  { options = {} }
) => (
  await read(options)
);
exports.run =
  async value => {
    return value;
  };
items.map(function () {
  function localCallback() {}
})();
(
  function () {
    function init() {}
  }
)();
`
	require.Equal(t, []localSymbol{
		{Kind: "function", Name: "module.exports.fetch", StartLine: 1, EndLine: 5},
		{Kind: "function", Name: "exports.run", StartLine: 6, EndLine: 9},
		{Kind: "function", Name: "init", StartLine: 15, EndLine: 15},
	}, localScannedSymbols(source, "javascript"))
}

func TestLocalJavaScriptCutPattern(t *testing.T) {
	const source = "module.exports = function* () {\n  yield /[}/{/\n  yield 2;"
	symbol := localScannedRange(t, source, "javascript", "module.exports")
	require.Equal(t, 3, symbol.EndLine)
}

func TestLocalJavaScriptRangeRoundTrip(t *testing.T) {
	const declaration = "exports.$read = async ({value}) => {\n  return value\n};\n"
	source := "// 中文\n" + declaration + "exports.truncated = function () {\n  return 1"
	server := sourceServer(t, source, "text/javascript")
	client := localRequesterFor(server)
	query := Query{URL: server.URL + "/bundle.cjs", Contract: abstract.ContractToolsFetch, MaxChars: 3}
	page, err := client.Fetch(t.Context(), abstract.ChannelContext{}, query)
	require.NoError(t, err)
	require.Len(t, page.Meta.Outline, 2)
	entry := page.Meta.Outline[0]
	require.Equal(t, "exports.$read", entry.Name)
	query.Offset, query.MaxChars = localOutlineRange(t, string(page.Body), "function "+entry.Name)
	require.Equal(t, entry.Offset, query.Offset)
	require.Equal(t, entry.Length, query.MaxChars)
	read, err := client.Fetch(t.Context(), abstract.ChannelContext{}, query)
	require.NoError(t, err)
	require.Equal(t, declaration, strings.SplitN(string(read.Body), "\n\n[TRUNCATED", 2)[0])
	require.Empty(t, read.Meta.Outline)
	last := page.Meta.Outline[1]
	require.Equal(t, len([]rune(source)), last.Offset+last.Length)
}
