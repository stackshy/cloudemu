package cloudfunctions

import (
	"encoding/json"
	"strconv"
	"strings"
)

const (
	gen1DocPrefix = "gen1/"
	gen2DocPrefix = "gen2/"
)

// documentStore keeps JSON documents by key; the Cloud Functions backend is one.
type documentStore interface {
	PutDocument(key string, doc json.RawMessage)
	Document(key string) (json.RawMessage, bool)
	DeleteDocument(key string)
	DocumentKeys(prefix string) []string
}

// gen2Document is a stored gen2 function with the deploy generation its wire
// shape does not carry.
type gen2Document struct {
	Function    *gen2Function `json:"function"`
	RevisionSeq int           `json:"revisionSeq"`
}

// loadGen2 returns a private copy of the gen2 function named fullName, or nil.
func (h *Handler) loadGen2(fullName string) *gen2Function {
	var doc gen2Document
	if !h.load(gen2DocPrefix+fullName, &doc) || doc.Function == nil {
		return nil
	}

	doc.Function.revisionSeq = doc.RevisionSeq

	return doc.Function
}

func (h *Handler) saveGen2(fullName string, fn *gen2Function) {
	h.save(gen2DocPrefix+fullName, gen2Document{Function: fn, RevisionSeq: fn.revisionSeq})
}

// gen2Names returns the resource names of every gen2 function, in order.
func (h *Handler) gen2Names() []string {
	keys := h.docs.DocumentKeys(gen2DocPrefix)
	for i := range keys {
		keys[i] = strings.TrimPrefix(keys[i], gen2DocPrefix)
	}

	return keys
}

// gen1Names returns the resource names of the gen1 functions with metadata.
func (h *Handler) gen1Names() []string {
	keys := h.docs.DocumentKeys(gen1DocPrefix)
	for i := range keys {
		keys[i] = strings.TrimPrefix(keys[i], gen1DocPrefix)
	}

	return keys
}

// loadGen1 returns the gen1 metadata of the function named fullName, or nil.
// The document is the v1 resource shape, which carries every field of it.
func (h *Handler) loadGen1(fullName string) *gen1Meta {
	var cf cloudFunction
	if !h.load(gen1DocPrefix+fullName, &cf) {
		return nil
	}

	version, err := strconv.ParseInt(cf.VersionID, 10, 64)
	if err != nil {
		version = 1
	}

	return &gen1Meta{
		serviceAccountEmail:        cf.ServiceAccountEmail,
		ingressSettings:            cf.IngressSettings,
		dockerRegistry:             cf.DockerRegistry,
		buildID:                    cf.BuildID,
		versionID:                  version,
		description:                cf.Description,
		eventTrigger:               cf.EventTrigger,
		sourceRepository:           cf.SourceRepository,
		sourceArchiveURL:           cf.SourceArchiveURL,
		sourceUploadURL:            cf.SourceUploadURL,
		maxInstances:               cf.MaxInstances,
		minInstances:               cf.MinInstances,
		vpcConnector:               cf.VPCConnector,
		vpcConnectorEgressSettings: cf.VPCConnectorEgressSettings,
		timeout:                    cf.Timeout,
	}
}

func (h *Handler) saveGen1(fullName string, m *gen1Meta) {
	h.save(gen1DocPrefix+fullName, cloudFunction{
		Name:                       fullName,
		ServiceAccountEmail:        m.serviceAccountEmail,
		IngressSettings:            m.ingressSettings,
		DockerRegistry:             m.dockerRegistry,
		BuildID:                    m.buildID,
		VersionID:                  strconv.FormatInt(m.versionID, 10),
		Description:                m.description,
		EventTrigger:               m.eventTrigger,
		SourceRepository:           m.sourceRepository,
		SourceArchiveURL:           m.sourceArchiveURL,
		SourceUploadURL:            m.sourceUploadURL,
		MaxInstances:               m.maxInstances,
		MinInstances:               m.minInstances,
		VPCConnector:               m.vpcConnector,
		VPCConnectorEgressSettings: m.vpcConnectorEgressSettings,
		Timeout:                    m.timeout,
	})
}

func (h *Handler) load(key string, v any) bool {
	raw, ok := h.docs.Document(key)

	return ok && json.Unmarshal(raw, v) == nil
}

// save stores v, which is always a plain wire struct that marshals.
func (h *Handler) save(key string, v any) {
	if raw, err := json.Marshal(v); err == nil {
		h.docs.PutDocument(key, raw)
	}
}
