package opensearch

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/stackshy/cloudemu/v2/providers/aws/opensearch/searchcluster"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

// This file is the REST API of the clusters (driver.DataPlane). Every operation
// runs through serve, which finds the domain and counts the request.

// serve runs one request on the cluster of a domain and counts it. missed tells
// the answers that report something missing, a 4xx for the metrics. A request
// that reaches no cluster is not counted.
func serve[T any](ctx context.Context, m *Mock, domainName string, missed func(T) bool,
	run func(c *searchcluster.Cluster) (T, error),
) (T, error) {
	c, err := m.openCluster(domainName)
	if err != nil {
		var none T

		return none, err
	}

	out, err := run(c)
	m.countRequest(ctx, domainName, err == nil && missed(out), err)

	return out, err
}

// served is the missed function of an operation whose answers all report
// success.
func served[T any](T) bool { return false }

// serveErr is serve for an operation without a result.
func (m *Mock) serveErr(ctx context.Context, domainName string, run func(c *searchcluster.Cluster) error) error {
	_, err := serve(ctx, m, domainName, served, func(c *searchcluster.Cluster) (struct{}, error) { return struct{}{}, run(c) })

	return err
}

// orEmpty reads a nil input as one that names nothing, which the cluster refuses.
func orEmpty[T any](in *T) *T {
	if in == nil {
		return new(T)
	}

	return in
}

func resolveOptions(sel driver.IndexSelector) searchcluster.ResolveOptions {
	return searchcluster.ResolveOptions{IgnoreUnavailable: sel.IgnoreUnavailable, ForbidNoIndices: sel.ForbidNoIndices}
}

func writeOptions(in *driver.WriteDocumentInput) searchcluster.WriteOptions {
	return searchcluster.WriteOptions{Create: in.Create, IfSeqNo: in.IfSeqNo, IfPrimaryTerm: in.IfPrimaryTerm}
}

// FindDomain returns the domain that has the endpoint ep.
//
//cloudemu:nointercept a routing lookup before the operation, not a request
func (m *Mock) FindDomain(_ context.Context, ep driver.DomainEndpoint) (string, error) {
	if ep.Region == m.opts.Region {
		if ep.Host == "" && ep.Name != "" {
			return ep.Name, nil
		}

		if name, ok := m.domainForHost(ep.Host); ok {
			return name, nil
		}
	}

	return "", notFound("No OpenSearch domain in %s has this endpoint", ep.Region)
}

// domainForHost returns the domain whose endpoint is host.
func (m *Mock) domainForHost(host string) (name string, ok bool) {
	// An endpoint is "search-<name>-<id>.<region>..." or "vpc-<name>-<id>...".
	label, _, _ := strings.Cut(host, ".")
	_, label, _ = strings.Cut(label, "-")

	i := strings.LastIndexByte(label, '-')
	if i < 0 {
		return "", false
	}

	dd, ok := m.lookup(label[:i])
	if !ok {
		return "", false
	}

	return label[:i], host == dd.status.Endpoint || host == dd.status.Endpoints["vpc"]
}

// RefuseRequest counts a request the cluster refuses with refusal.
func (m *Mock) RefuseRequest(ctx context.Context, domainName string, refusal error) error {
	if refusal == nil {
		return validation("A refusal is required")
	}

	return m.serveErr(ctx, domainName, func(*searchcluster.Cluster) error { return refusal })
}

// GetClusterInfo describes the cluster and its version, the answer to GET /.
func (m *Mock) GetClusterInfo(ctx context.Context, domainName string) (map[string]any, error) {
	return serve(ctx, m, domainName, served, func(c *searchcluster.Cluster) (map[string]any, error) {
		return c.Info(), nil
	})
}

// GetClusterHealth reports the shard allocation of a cluster.
func (m *Mock) GetClusterHealth(ctx context.Context, domainName string, in driver.ClusterHealthInput,
) (*driver.ClusterHealth, error) {
	missed := func(h *driver.ClusterHealth) bool { return h.TimedOut }

	return serve(ctx, m, domainName, missed, func(c *searchcluster.Cluster) (*driver.ClusterHealth, error) {
		return c.Health(in)
	})
}

// ListIndexStats lists the size and health of the matching indexes by name.
func (m *Mock) ListIndexStats(ctx context.Context, domainName string, sel driver.IndexSelector) ([]driver.IndexStats, error) {
	return serve(ctx, m, domainName, served, func(c *searchcluster.Cluster) ([]driver.IndexStats, error) {
		return c.CatIndices(sel.Names, resolveOptions(sel))
	})
}

// PutIndex creates an index from its settings and mappings.
func (m *Mock) PutIndex(ctx context.Context, domainName, indexName string, body []byte) error {
	return m.serveErr(ctx, domainName, func(c *searchcluster.Cluster) error { return c.CreateIndex(indexName, body) })
}

// DescribeIndexes returns the selected parts of the matching indexes, by index
// name.
func (m *Mock) DescribeIndexes(ctx context.Context, domainName string, in driver.DescribeIndexesInput) (map[string]any, error) {
	parts := searchcluster.IndexParts{Settings: in.Settings, Mappings: in.Mappings, Aliases: in.Aliases}

	return serve(ctx, m, domainName, served, func(c *searchcluster.Cluster) (map[string]any, error) {
		return c.GetIndex(in.Names, parts, resolveOptions(in.IndexSelector))
	})
}

// IndexesExist reports whether every named index exists.
func (m *Mock) IndexesExist(ctx context.Context, domainName, indexes string) (bool, error) {
	return serve(ctx, m, domainName, func(exist bool) bool { return !exist }, func(c *searchcluster.Cluster) (bool, error) {
		return c.IndexExists(indexes), nil
	})
}

// DeleteIndexes deletes the matching indexes with their documents.
func (m *Mock) DeleteIndexes(ctx context.Context, domainName string, sel driver.IndexSelector) error {
	return m.serveErr(ctx, domainName, func(c *searchcluster.Cluster) error { return c.DeleteIndex(sel.Names, resolveOptions(sel)) })
}

// PutIndexMapping adds fields to the mapping of the matching indexes.
func (m *Mock) PutIndexMapping(ctx context.Context, domainName string, sel driver.IndexSelector, body []byte) error {
	return m.serveErr(ctx, domainName, func(c *searchcluster.Cluster) error { return c.PutMapping(sel.Names, body, resolveOptions(sel)) })
}

// PutIndexSettings changes the dynamic settings of the matching indexes.
func (m *Mock) PutIndexSettings(ctx context.Context, domainName string, sel driver.IndexSelector, body []byte) error {
	return m.serveErr(ctx, domainName, func(c *searchcluster.Cluster) error { return c.PutSettings(sel.Names, body, resolveOptions(sel)) })
}

// RefreshIndexes returns the shards a refresh covers. Writes are searchable at once.
func (m *Mock) RefreshIndexes(ctx context.Context, domainName string, sel driver.IndexSelector,
) (*driver.ShardResult, error) {
	return serve(ctx, m, domainName, served, func(c *searchcluster.Cluster) (*driver.ShardResult, error) {
		return c.Refresh(sel.Names, resolveOptions(sel))
	})
}

// IndexDocument stores a document.
func (m *Mock) IndexDocument(ctx context.Context, domainName string, in *driver.WriteDocumentInput,
) (*driver.WriteResult, error) {
	in = orEmpty(in)

	return serve(ctx, m, domainName, served, func(c *searchcluster.Cluster) (*driver.WriteResult, error) {
		return c.IndexDocument(in.Index, in.ID, in.Body, writeOptions(in))
	})
}

// UpdateDocument merges a partial document into a stored one.
func (m *Mock) UpdateDocument(ctx context.Context, domainName string, in *driver.WriteDocumentInput,
) (*driver.WriteResult, error) {
	in = orEmpty(in)

	return serve(ctx, m, domainName, served, func(c *searchcluster.Cluster) (*driver.WriteResult, error) {
		return c.UpdateDocument(in.Index, in.ID, in.Body, writeOptions(in))
	})
}

// DeleteDocument deletes a document. A missing one gives the not_found result.
func (m *Mock) DeleteDocument(ctx context.Context, domainName string, in driver.DeleteDocumentInput) (*driver.WriteResult, error) {
	missed := func(r *driver.WriteResult) bool { return r.Result == driver.ResultNotFound }
	opts := searchcluster.WriteOptions{Create: in.Create, IfSeqNo: in.IfSeqNo, IfPrimaryTerm: in.IfPrimaryTerm}

	return serve(ctx, m, domainName, missed, func(c *searchcluster.Cluster) (*driver.WriteResult, error) {
		return c.DeleteDocument(in.Index, in.ID, opts)
	})
}

// GetDocument returns a document. A missing one has Found false.
func (m *Mock) GetDocument(ctx context.Context, domainName string, in *driver.GetDocumentInput,
) (*driver.GetResult, error) {
	in = orEmpty(in)
	missed := func(r *driver.GetResult) bool { return !r.Found }

	return serve(ctx, m, domainName, missed, func(c *searchcluster.Cluster) (*driver.GetResult, error) {
		return c.GetDocument(in.Index, in.ID, in.Source)
	})
}

// GetDocumentSource returns the source of a document. A missing one is an error.
func (m *Mock) GetDocumentSource(ctx context.Context, domainName string, in *driver.GetDocumentInput,
) (json.RawMessage, error) {
	in = orEmpty(in)

	return serve(ctx, m, domainName, served, func(c *searchcluster.Cluster) (json.RawMessage, error) {
		return c.GetSource(in.Index, in.ID, in.Source)
	})
}

// MultiGetDocuments reads several documents.
func (m *Mock) MultiGetDocuments(ctx context.Context, domainName string, in *driver.MultiGetInput,
) ([]driver.MultiGetItem, error) {
	in = orEmpty(in)

	return serve(ctx, m, domainName, served, func(c *searchcluster.Cluster) ([]driver.MultiGetItem, error) {
		return c.MultiGet(in)
	})
}

// BulkDocuments runs the actions of a bulk body.
func (m *Mock) BulkDocuments(ctx context.Context, domainName, defaultIndex string, body []byte,
) ([]driver.BulkItem, error) {
	return serve(ctx, m, domainName, served, func(c *searchcluster.Cluster) ([]driver.BulkItem, error) {
		return c.Bulk(defaultIndex, body)
	})
}

// SearchDocuments runs a search over the matching indexes.
func (m *Mock) SearchDocuments(ctx context.Context, domainName string, in driver.SearchInput) (*driver.SearchResult, error) {
	return serve(ctx, m, domainName, served, func(c *searchcluster.Cluster) (*driver.SearchResult, error) {
		if in.RequireAllShards {
			return c.SearchAllShards(in.Names, in.Body, resolveOptions(in.IndexSelector))
		}

		return c.Search(in.Names, in.Body, resolveOptions(in.IndexSelector))
	})
}

// CountDocuments counts the documents that match a query.
func (m *Mock) CountDocuments(ctx context.Context, domainName string, sel driver.IndexSelector, body []byte,
) (*driver.CountResult, error) {
	return serve(ctx, m, domainName, served, func(c *searchcluster.Cluster) (*driver.CountResult, error) {
		return c.Count(sel.Names, body, resolveOptions(sel))
	})
}

// DeleteDocumentsByQuery deletes the documents that match a query.
func (m *Mock) DeleteDocumentsByQuery(ctx context.Context, domainName string, in driver.DeleteByQueryInput,
) (*driver.DeleteByQueryResult, error) {
	return serve(ctx, m, domainName, served, func(c *searchcluster.Cluster) (*driver.DeleteByQueryResult, error) {
		return c.DeleteByQuery(in.Names, in.Body, in.ScrollSize, resolveOptions(in.IndexSelector))
	})
}
