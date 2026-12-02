package uuid

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewIsVersion4(t *testing.T) {
	u := New()
	assert.NotEqual(t, Nil, u)
	assert.Equal(t, byte(0x40), u[6]&0xf0)
	assert.Equal(t, byte(0x80), u[8]&0xc0)
	assert.NotEqual(t, u, New())
}

func TestParseRoundTrip(t *testing.T) {
	s := "6ba7b810-9dad-41d1-80b4-00c04fd430c8"
	u, err := Parse(s)
	require.NoError(t, err)
	assert.Equal(t, s, u.String())
	assert.Equal(t, "00000000-0000-0000-0000-000000000000", Nil.String())
}

func TestParseInvalid(t *testing.T) {
	for _, s := range []string{"", "6ba7b810", "6ba7b810-9dad-41d1-80b4-00c04fd430cz", "6ba7b8109dad-41d1-80b4-00c04fd430c8-"} {
		_, err := Parse(s)
		assert.Error(t, err, s)
	}
}

func TestJSON(t *testing.T) {
	u := New()
	data, err := json.Marshal(map[string]UUID{"id": u})
	require.NoError(t, err)
	assert.JSONEq(t, `{"id":"`+u.String()+`"}`, string(data))

	var out map[string]UUID
	require.NoError(t, json.Unmarshal(data, &out))
	assert.Equal(t, u, out["id"])
}
