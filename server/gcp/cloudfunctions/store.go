package cloudfunctions

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	cfprov "github.com/stackshy/cloudemu/v2/providers/gcp/cloudfunctions"
)

// documentStore keeps JSON documents by key; the Cloud Functions backend is one.
type documentStore interface {
	WriteFunctionDocument(ctx context.Context, w cfprov.DocumentWrite) error
	DeleteFunctionDocument(ctx context.Context, del cfprov.DocumentDelete) error
	Document(key string) (json.RawMessage, bool)
	DocumentKeys(prefix string) []string
}

// gen2Document is a stored gen2 function with the deploy generation its wire
// shape does not carry.
type gen2Document struct {
	Function    *gen2Function `json:"function"`
	RevisionSeq int           `json:"revisionSeq"`
}

// decodeGen2 returns the function of a stored gen2 document, or nil.
func decodeGen2(raw json.RawMessage) *gen2Function {
	var doc gen2Document
	if json.Unmarshal(raw, &doc) != nil || doc.Function == nil {
		return nil
	}

	doc.Function.revisionSeq = doc.RevisionSeq

	return doc.Function
}

// loadGen2 returns a private copy of the gen2 function named fullName, or nil.
func (h *Handler) loadGen2(fullName string) *gen2Function {
	raw, ok := h.docs.Document(cfprov.Gen2.DocumentKey(fullName))
	if !ok {
		return nil
	}

	return decodeGen2(raw)
}

// saveGen2 ends the create or update of a gen2 function.
func (h *Handler) saveGen2(ctx context.Context, fullName string, fn *gen2Function, verb string) error {
	doc, err := json.Marshal(gen2Document{Function: fn, RevisionSeq: fn.revisionSeq})
	if err != nil {
		return err
	}

	return h.docs.WriteFunctionDocument(ctx, cfprov.DocumentWrite{
		Generation: cfprov.Gen2, Name: fullName, Verb: verb, Document: doc, Stages: deployStages(fn),
	})
}

// gen2Names returns the resource names of every gen2 function, in order.
func (h *Handler) gen2Names() []string { return h.documentNames(cfprov.Gen2) }

// gen1Names returns the resource names of the gen1 functions with metadata.
func (h *Handler) gen1Names() []string { return h.documentNames(cfprov.Gen1) }

func (h *Handler) documentNames(g cfprov.Generation) []string {
	prefix := g.DocumentKey("")

	keys := h.docs.DocumentKeys(prefix)
	for i := range keys {
		keys[i] = strings.TrimPrefix(keys[i], prefix)
	}

	return keys
}

// loadGen1 returns the gen1 metadata of the function named fullName, or nil.
func (h *Handler) loadGen1(fullName string) *gen1Meta {
	raw, ok := h.docs.Document(cfprov.Gen1.DocumentKey(fullName))
	if !ok {
		return nil
	}

	return decodeGen1(raw)
}

// decodeGen1 returns the metadata in a stored gen1 document, or nil. The
// document is the v1 resource shape, which carries every field of it.
func decodeGen1(raw json.RawMessage) *gen1Meta {
	var cf cloudFunction
	if json.Unmarshal(raw, &cf) != nil {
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
	}
}

// saveGen1 ends the create or update of a gen1 function.
func (h *Handler) saveGen1(ctx context.Context, fullName string, m *gen1Meta, verb string) error {
	doc, err := json.Marshal(cloudFunction{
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
	})
	if err != nil {
		return err
	}

	return h.docs.WriteFunctionDocument(ctx, cfprov.DocumentWrite{
		Generation: cfprov.Gen1, Name: fullName, Verb: verb, Document: doc,
	})
}

// removeDocument ends the delete of a function.
func (h *Handler) removeDocument(ctx context.Context, del cfprov.DocumentDelete) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	return h.docs.DeleteFunctionDocument(ctx, del)
}
