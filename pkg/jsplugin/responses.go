package jsplugin

import (
	_ "embed"
	"sync"

	"github.com/Calcium-Ion/moejs"
)

//go:embed responses.js
var responsesSource string

// Share bytecode only. The functions execute in the plugin's own realm
// under the same interrupt budget, without copying media through Go.
var responseScript = sync.OnceValues(func() (*moejs.Script, error) {
	return moejs.CompileScript("utils.responses.js", responsesSource)
})

func injectResponseUtils(runtime *moejs.Runtime) error {
	script, err := responseScript()
	if err != nil {
		return err
	}
	_, err = runtime.RunScript(script)
	return err
}
