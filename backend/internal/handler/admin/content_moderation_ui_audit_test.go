package admin

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestContentModerationUIAuditRejectsNestedGlobalRules(t *testing.T) {
	var input contentModerationConfigRequest
	err := json.Unmarshal([]byte(`{"engine_configs":{"typesafe":{"local_rules":[{"id":"r","action":"block"}]}}}`), &input)
	require.ErrorContains(t, err, "顶层")
}

func TestContentModerationUIAuditNullDoesNotClearRules(t *testing.T) {
	var nullInput, emptyInput contentModerationConfigRequest
	require.NoError(t, json.Unmarshal([]byte(`{"local_rules":null,"keyword_exceptions":null}`), &nullInput))
	require.Nil(t, nullInput.LocalRules)
	require.Nil(t, nullInput.KeywordExceptions)
	require.NoError(t, json.Unmarshal([]byte(`{"local_rules":[],"keyword_exceptions":[]}`), &emptyInput))
	require.NotNil(t, emptyInput.LocalRules)
	require.NotNil(t, emptyInput.KeywordExceptions)
	require.Empty(t, *emptyInput.LocalRules)
	require.Empty(t, *emptyInput.KeywordExceptions)
}

func TestContentModerationUIAuditRejectsUnknownExceptionField(t *testing.T) {
	var input contentModerationConfigRequest
	err := json.Unmarshal([]byte(`{"local_rules":[{"id":"r","name":"r","action":"block","scopes":["current_user"],"match":"any","unit":"message","conditions":[{"type":"contains","value":"洗钱"}],"exception":[{"type":"contains","value":"反洗钱"}]}]}`), &input)
	require.ErrorContains(t, err, "unknown field")
}
