package dns

import (
	"os"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vishvananda/netlink"
)

func TestSetupInterface(t *testing.T) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		t.Skip("creating a dummy interface needs root on Linux")
	}
	if _, err := netlink.LinkByName(ifaceName); err == nil {
		t.Skipf("%s already exists", ifaceName)
	}
	t.Cleanup(func() {
		if link, err := netlink.LinkByName(ifaceName); err == nil {
			_ = netlink.LinkDel(link)
		}
	})

	require.NoError(t, setupInterface())
	// Already set up: no-op
	require.NoError(t, setupInterface())

	link, err := netlink.LinkByName(ifaceName)
	require.NoError(t, err)
	addrs, err := netlink.AddrList(link, netlink.FAMILY_V4)
	require.NoError(t, err)
	require.Len(t, addrs, 1)
	assert.True(t, addrs[0].IP.Equal(Address))

	// Address can be bound on port 53
	ln, err := listen(addrs[0].IP.String() + ":53")
	require.NoError(t, err)
	require.NoError(t, ln.shutdown(t.Context()))
}
