package azurestorage

import (
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// SASVersion is the signed storage service version (sv) of the SAS tokens the
// emulator signs.
const SASVersion = "2022-11-02"

// The versions that changed what a service SAS signs. They compare as text.
const (
	sasVersionResource        = "2018-11-09" // sr and the snapshot time
	sasVersionEncryptionScope = "2020-12-06" // ses
)

// The query parameters of a SAS token.
const (
	paramSignature         = "sig"
	paramVersion           = "sv"
	paramServices          = "ss"
	paramResourceTypes     = "srt"
	paramPermission        = "sp"
	paramStart             = "st"
	paramExpiry            = "se"
	paramIP                = "sip"
	paramProtocol          = "spr"
	paramResource          = "sr"
	paramIdentifier        = "si"
	paramEncryptionScope   = "ses"
	paramTable             = "tn"
	paramDelegatedObjectID = "skoid"
)

// The sr of a SAS for one snapshot and for one version of a blob, and the query
// parameters that name them.
const (
	blobSnapshot     = "bs"
	blobVersion      = "bv"
	paramSnapshot    = "snapshot"
	paramBlobVersion = "versionid"
)

// SAS is a shared access signature: the parameters of an account SAS or of a
// service SAS. Resource is the canonicalized resource a service SAS is for.
type SAS struct {
	params   url.Values
	Resource string
}

// RequestSAS reads the SAS token r signs in with. An Authorization header goes
// before a token in the query.
func RequestSAS(r *http.Request) (s SAS, ok bool) {
	if r.Header.Get("Authorization") != "" {
		return s, false
	}

	return ParseSAS(r.URL.Query())
}

// ParseSAS reads the SAS token of a request's query. ok is false when the
// query carries none.
func ParseSAS(q url.Values) (s SAS, ok bool) {
	return SAS{params: q}, q.Get(paramSignature) != ""
}

// SASFields are the parameters of a new SAS token. Services and ResourceTypes
// belong to an account SAS, Resource and Identifier to a service SAS.
type SASFields struct {
	Services, ResourceTypes            string
	Resource, Identifier               string
	Permission, Start, Expiry          string
	IP, Protocol, CanonicalizedStorage string
}

// NewAccountSAS signs an account SAS of account with key.
// https://learn.microsoft.com/en-us/rest/api/storageservices/create-account-sas
func NewAccountSAS(account, key string, f *SASFields) url.Values {
	s := SAS{params: f.values()}
	s.params.Set(paramSignature, Sign(key, s.accountString(account)))

	return s.params
}

// NewServiceSAS signs a service SAS of svc with key.
// https://learn.microsoft.com/en-us/rest/api/storageservices/create-service-sas
func NewServiceSAS(svc Service, key string, f *SASFields) url.Values {
	s := SAS{params: f.values(), Resource: f.CanonicalizedStorage}
	s.params.Set(paramSignature, Sign(key, s.serviceString(svc)))

	return s.params
}

func (f *SASFields) values() url.Values {
	q := url.Values{paramVersion: {SASVersion}}

	for name, v := range map[string]string{
		paramServices: f.Services, paramResourceTypes: f.ResourceTypes, paramResource: f.Resource, paramIdentifier: f.Identifier,
		paramPermission: f.Permission, paramStart: f.Start, paramExpiry: f.Expiry, paramIP: f.IP, paramProtocol: f.Protocol,
	} {
		if v != "" {
			q.Set(name, v)
		}
	}

	return q
}

// Account reports whether s is an account SAS.
func (s SAS) Account() bool { return s.params.Get(paramServices) != "" }

// UserDelegated reports whether s is signed with a user delegation key.
func (s SAS) UserDelegated() bool { return s.params.Get(paramDelegatedObjectID) != "" }

// Services are the letters of the services an account SAS opens.
func (s SAS) Services() string { return s.params.Get(paramServices) }

// ResourceTypes are the letters of the resource types an account SAS opens.
func (s SAS) ResourceTypes() string { return s.params.Get(paramResourceTypes) }

// Permission are the permission letters of s.
func (s SAS) Permission() string { return s.params.Get(paramPermission) }

// Start and Expiry bound the time s is valid.
func (s SAS) Start() string { return s.params.Get(paramStart) }

// Expiry is the time s ends.
func (s SAS) Expiry() string { return s.params.Get(paramExpiry) }

// Identifier names the stored access policy s takes its limits from.
func (s SAS) Identifier() string { return s.params.Get(paramIdentifier) }

// Table is the table a service SAS of the table service is for.
func (s SAS) Table() string { return s.params.Get(paramTable) }

// OnContainer reports whether a service SAS of the blob service is for a whole
// container.
func (s SAS) OnContainer() bool { return s.params.Get(paramResource) == "c" }

// OnMoment reports whether a service SAS of the blob service is for one snapshot
// or version of a blob.
func (s SAS) OnMoment() bool {
	sr := s.params.Get(paramResource)

	return !s.Account() && (sr == blobSnapshot || sr == blobVersion)
}

// NamesMoment reports whether the request of a SAS for one snapshot or version
// names that one and no other.
func (s SAS) NamesMoment() bool {
	signed, other := s.moment()

	return signed != "" && other == ""
}

// moment is the snapshot or the version s signs, and what the request names of
// the other kind. A SAS for a blob or a container signs neither.
func (s SAS) moment() (signed, other string) {
	snapshot, version := s.params.Get(paramSnapshot), s.params.Get(paramBlobVersion)

	switch s.params.Get(paramResource) {
	case blobSnapshot:
		return snapshot, version
	case blobVersion:
		return version, snapshot
	}

	return "", ""
}

// SignedWith reports whether the signature of s was made with key, for svc of
// account.
func (s SAS) SignedWith(svc Service, account, key string) bool {
	toSign := s.serviceString(svc)
	if s.Account() {
		toSign = s.accountString(account)
	}

	return equalSignature(Sign(key, toSign), s.params.Get(paramSignature))
}

func (s SAS) fields(names ...string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = s.params.Get(n)
	}

	return out
}

func (s SAS) accountString(account string) string {
	f := append([]string{account}, s.fields(paramPermission, paramServices, paramResourceTypes, paramStart, paramExpiry,
		paramIP, paramProtocol, paramVersion)...)

	if s.params.Get(paramVersion) >= sasVersionEncryptionScope {
		f = append(f, s.params.Get(paramEncryptionScope))
	}

	return join(f...) + "\n"
}

func (s SAS) serviceString(svc Service) string {
	f := append(s.fields(paramPermission, paramStart, paramExpiry), s.Resource)
	f = append(f, s.fields(paramIdentifier, paramIP, paramProtocol, paramVersion)...)

	switch svc {
	case TableService:
		k := s.KeyRange()
		f = append(f, k.StartPartition, k.StartRow, k.EndPartition, k.EndRow)
	case BlobService:
		if s.params.Get(paramVersion) >= sasVersionResource {
			moment, _ := s.moment()
			f = append(f, s.params.Get(paramResource), moment)
		}

		if s.params.Get(paramVersion) >= sasVersionEncryptionScope {
			f = append(f, s.params.Get(paramEncryptionScope))
		}

		f = append(f, s.fields("rscc", "rscd", "rsce", "rscl", "rsct")...)
	case QueueService:
	}

	return join(f...)
}

// KeyRange is the part of a table a SAS opens. An empty field is no limit.
type KeyRange struct{ StartPartition, StartRow, EndPartition, EndRow string }

// KeyRange returns the keys of a table SAS.
func (s SAS) KeyRange() KeyRange {
	return KeyRange{
		StartPartition: s.params.Get("spk"), StartRow: s.params.Get("srk"),
		EndPartition: s.params.Get("epk"), EndRow: s.params.Get("erk"),
	}
}

// From returns the keys a query starts at: those of its continuation token, or
// the start of the range when that is later.
func (k KeyRange) From(partitionKey, rowKey string) (fromPartition, fromRow string) {
	if partitionKey < k.StartPartition || (partitionKey == k.StartPartition && rowKey < k.StartRow) {
		return k.StartPartition, k.StartRow
	}

	return partitionKey, rowKey
}

// Contains reports whether the entity with these keys is in the range. A row
// key only limits the partition it is given with.
func (k KeyRange) Contains(partitionKey, rowKey string) bool {
	switch {
	case partitionKey < k.StartPartition, partitionKey == k.StartPartition && rowKey < k.StartRow:
		return false
	case k.EndPartition == "":
		return true
	case partitionKey > k.EndPartition:
		return false
	}

	return partitionKey < k.EndPartition || k.EndRow == "" || rowKey <= k.EndRow
}

// LimitsIP reports whether s is for some callers only.
func (s SAS) LimitsIP() bool { return s.params.Get(paramIP) != "" }

// AllowsIP reports whether a caller at addr is in the signed address or range
// of addresses. A SAS without one allows every caller.
func (s SAS) AllowsIP(addr netip.Addr) bool {
	from, to, isRange := strings.Cut(s.params.Get(paramIP), "-")
	if from == "" {
		return true
	}

	if !isRange {
		to = from
	}

	low, err := netip.ParseAddr(from)
	if err != nil {
		return false
	}

	high, err := netip.ParseAddr(to)
	if err != nil {
		return false
	}

	addr = addr.Unmap()

	return addr.Compare(low) >= 0 && addr.Compare(high) <= 0
}

// CanonicalizedResource is the resource a service SAS of svc signs. path is
// the container, blob, queue or table below the account.
func CanonicalizedResource(svc Service, account, path string) string {
	return "/" + svc.name() + "/" + account + "/" + strings.Trim(path, "/")
}

// ParseSASTime parses a st or se value, which may carry a date only, seconds
// or parts of a second. ok is false for any other value.
func ParseSASTime(v string) (t time.Time, ok bool) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04Z07:00", time.DateOnly} {
		if parsed, err := time.Parse(layout, v); err == nil {
			return parsed.UTC(), true
		}
	}

	return time.Time{}, false
}
