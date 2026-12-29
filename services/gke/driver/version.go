package driver

import "cmp"

// Release channel names accepted by cluster.releaseChannel.channel.
const (
	ChannelUnspecified = "UNSPECIFIED"
	ChannelRapid       = "RAPID"
	ChannelRegular     = "REGULAR"
	ChannelStable      = "STABLE"
	ChannelExtended    = "EXTENDED"
)

// The master and node versions the emulator offers.
const (
	// StubMasterVer is the default version of a cluster and of getServerConfig.
	StubMasterVer = "1.30.0-gke.0"

	versionNewest   = "1.31.1-gke.0"
	versionRapid    = "1.31.0-gke.0"
	versionStable   = "1.29.0-gke.0"
	versionExtended = "1.28.0-gke.0"
)

// validVersions lists the offered versions, newest first. getServerConfig
// advertises them and create validates against them.
//
//nolint:gochecknoglobals // read-only table.
var validVersions = []string{versionNewest, versionRapid, StubMasterVer, versionStable, versionExtended}

// channelDefaults maps a release channel to the version a cluster created on it
// receives when the request names none.
var channelDefaults = map[string]string{ //nolint:gochecknoglobals // read-only table.
	ChannelRapid:    versionRapid,
	ChannelRegular:  StubMasterVer,
	ChannelStable:   versionStable,
	ChannelExtended: versionExtended,
}

// ValidVersions returns the versions getServerConfig advertises, newest first.
func ValidVersions() []string { return append([]string(nil), validVersions...) }

// channelVersions lists the versions each release channel offers, newest first.
var channelVersions = map[string][]string{ //nolint:gochecknoglobals // read-only table.
	ChannelRapid:    {versionNewest, versionRapid, StubMasterVer},
	ChannelRegular:  {versionRapid, StubMasterVer, versionStable},
	ChannelStable:   {StubMasterVer, versionStable, versionExtended},
	ChannelExtended: {versionStable, versionExtended},
}

// validImageTypes are the node image types getServerConfig advertises.
var validImageTypes = []string{ //nolint:gochecknoglobals // read-only table.
	"COS_CONTAINERD", "UBUNTU_CONTAINERD", "WINDOWS_LTSC_CONTAINERD", "WINDOWS_SAC_CONTAINERD",
}

// ChannelValidVersions returns the versions a release channel offers.
func ChannelValidVersions(channel string) []string {
	return append([]string(nil), channelVersions[channel]...)
}

// ValidImageTypes returns the node image types getServerConfig advertises.
func ValidImageTypes() []string { return append([]string(nil), validImageTypes...) }

// ChannelDefaultVersion returns the default version of a release channel.
func ChannelDefaultVersion(channel string) string { return channelDefaults[channel] }

// VersionOrDefault returns the version of a cluster, or the default for one that
// has none recorded.
func VersionOrDefault(v string) string {
	return cmp.Or(v, StubMasterVer)
}
