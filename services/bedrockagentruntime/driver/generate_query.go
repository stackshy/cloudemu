package driver

import "context"

// GeneratedQuery is a query generated from natural language (REDSHIFT_SQL).
type GeneratedQuery struct {
	Type string
	SQL  string
}

// QueryGenerator turns natural language into SQL (TEXT_TO_SQL).
//
// The query targets a structured (SQL) knowledge base.
type QueryGenerator interface {
	GenerateQuery(ctx context.Context, text, knowledgeBaseARN string) ([]GeneratedQuery, error)
}

// QueryTransformer is an OPTIONAL capability, discovered by type assertion:
// GenerateQuery with the transformation mode of the request.
type QueryTransformer interface {
	TransformQuery(ctx context.Context, mode, text, knowledgeBaseARN string) ([]GeneratedQuery, error)
}
