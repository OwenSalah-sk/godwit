package ai

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAntigravityCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	input := filepath.Join(dir, "stdin")
	t.Setenv("AGY_TEST_INPUT", input)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "agy"), []byte(`#!/bin/sh
case "$*" in
 *models) printf 'gemini-test\tGemini Test\n'; exit;;
esac
test -f .agents/agents/godwit.md || exit 1
case "$*" in
 *"mcp(*)"*"--model=gemini-test"*) ;;
 *) exit 2;;
esac
cat > "$AGY_TEST_INPUT"
case "$*" in
 *--json-schema*) grep -Fq 'tools: [finish]' .agents/agents/godwit.md || exit 3
printf '%s\n' '{"event":"result","result":{"status":"SUCCESS","structured_output":{"name":"search","arguments":"{\"q\":\"invoice\"}"}}}';;
 *) echo '{"event":"result","result":{"status":"SUCCESS","response":"OK","usage":{"input_tokens":17,"output_tokens":2}}}';;
esac
`), 0700))
	m := ResolvedModel{Kind: KindAntigravity, BaseURL: "https://antigravity.google", Model: "gemini-test"}
	models, err := ListModelsNamed(t.Context(), nil, m.Kind, m.BaseURL, "")
	require.NoError(t, err)
	require.Equal(t, []Model{{"gemini-test", "Gemini Test"}}, models)
	e, _ := maskedEngine(t)
	evs, res := run(e, Request{Model: m, Prompt: "card " + testCard})
	require.Nil(t, res.Err)
	require.Equal(t, "OK", streamed(evs))
	require.Equal(t, 17, res.Usage.Input)
	b, err := os.ReadFile(input)
	require.NoError(t, err)
	require.NotContains(t, string(b), testCard)
	require.Contains(t, string(b), "BANK_CARD")
	_, res = run(e, Request{Model: m, Prompt: "find invoice", Tools: []ToolSpec{{Name: "search", Schema: piSearch, NeedsApproval: true}}})
	require.Nil(t, res.Err)
	require.Len(t, res.Interrupts, 1)
}
