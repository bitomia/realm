package process

import (
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Check that the field tag conforms the camelcase syntax.
// For example StartCmd related errors should report start_cmd
func jsonFieldName(t *testing.T, field string) string {
	t.Helper()

	f, ok := reflect.TypeFor[ProcessConfig]().FieldByName(field)
	require.True(t, ok, "ProcessConfig has no field %s", field)

	name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
	require.NotEmpty(t, name, "ProcessConfig.%s has no json tag", field)

	return name
}

func TestNewProcessDriverMissingStartCmdErrorUsesJSONName(t *testing.T) {
	_, err := NewProcessDriver(map[string]any{})

	require.Error(t, err)
	require.Contains(t, err.Error(), jsonFieldName(t, "StartCmd"))
}

func TestNewProcessDriverInvalidStopSignalErrorUsesJSONName(t *testing.T) {
	_, err := NewProcessDriver(map[string]any{
		jsonFieldName(t, "StartCmd"):   "true",
		jsonFieldName(t, "StopSignal"): "SIGFOO",
	})

	require.Error(t, err)
	require.Contains(t, err.Error(), jsonFieldName(t, "StopSignal"))
}
