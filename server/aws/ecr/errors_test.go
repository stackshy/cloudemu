package ecr

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
)

var updateErrorsGolden = flag.Bool("update", false, "rewrite testdata/errors.golden from what today's error writers answer")

// errorsGoldenECRException stands in for the provider errors that answer
// ECRException, which the test cannot build.
type errorsGoldenECRException struct {
	code cerrors.Code
	r0   string
}

func (e *errorsGoldenECRException) Error() string {
	return cerrors.New(e.code, servetest.ErrorGoldenMessage).Error()
}

func (e *errorsGoldenECRException) Unwrap() error {
	return cerrors.New(e.code, servetest.ErrorGoldenMessage)
}

func (e *errorsGoldenECRException) ECRException() string { return e.r0 }

// TestErrorsGolden pins what this package's error writers answer today:
// every cerrors code through each writer that takes an error, every reason,
// exception, sentinel or message keyword a writer tells apart, and every
// explicit (status, code) pair a handler passes to a writer. An F1 commit may
// change only the codes it names; an m-commit changes nothing.
func TestErrorsGolden(t *testing.T) {
	var cases []servetest.ErrorCase

	add := func(section, name string, write func(w http.ResponseWriter, r *http.Request)) {
		cases = append(cases, servetest.ErrorCase{Section: section, Name: name, Write: write})
	}
	codes := func(writer string, write func(w http.ResponseWriter, r *http.Request, err error)) {
		for _, code := range []cerrors.Code{
			cerrors.NotFound, cerrors.AlreadyExists, cerrors.InvalidArgument, cerrors.FailedPrecondition, cerrors.PermissionDenied,
			cerrors.Throttled, cerrors.Internal, cerrors.Unimplemented, cerrors.ResourceExhausted, cerrors.Unavailable,
			cerrors.Unauthenticated, cerrors.Aborted,
		} {
			add(servetest.ErrorSectionCodes, writer+" "+code.String(), func(w http.ResponseWriter, r *http.Request) {
				write(w, r, cerrors.New(code, servetest.ErrorGoldenMessage))
			})
		}
	}
	reason := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionReasons, name, write)
	}
	pair := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionPairs, name, write)
	}

	codes("Handler.writeLayerPartErr", func(w http.ResponseWriter, r *http.Request, err error) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, err)
	})
	codes("refuseReference", func(w http.ResponseWriter, r *http.Request, err error) { refuseReference(w, err, "digest") })
	codes("writeBackendErr", func(w http.ResponseWriter, r *http.Request, err error) { writeBackendErr(w, err) })
	codes("writeErr", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, err) })
	codes("writePresignedErr", func(w http.ResponseWriter, r *http.Request, err error) { writePresignedErr(w, err) })
	codes("writePutErr", func(w http.ResponseWriter, r *http.Request, err error) { writePutErr(w, err, "repo", "tag") })
	codes("writePutImageErr", func(w http.ResponseWriter, r *http.Request, err error) { writePutImageErr(w, err) })
	reason("Handler.writeLayerPartErr apiError{code=NotFound exception=ImageNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, &errorsGoldenECRException{code: cerrors.NotFound, r0: "ImageNotFoundException"})
	})
	reason("Handler.writeLayerPartErr apiError{code=NotFound exception=LayersNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, &errorsGoldenECRException{code: cerrors.NotFound, r0: "LayersNotFoundException"})
	})
	reason("Handler.writeLayerPartErr apiError{code=NotFound exception=LifecyclePolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, &errorsGoldenECRException{code: cerrors.NotFound, r0: "LifecyclePolicyNotFoundException"})
	})
	reason("Handler.writeLayerPartErr apiError{code=NotFound exception=LifecyclePolicyPreviewNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, &errorsGoldenECRException{code: cerrors.NotFound, r0: "LifecyclePolicyPreviewNotFoundException"})
	})
	reason("Handler.writeLayerPartErr apiError{code=NotFound exception=PullThroughCacheRuleNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, &errorsGoldenECRException{code: cerrors.NotFound, r0: "PullThroughCacheRuleNotFoundException"})
	})
	reason("Handler.writeLayerPartErr apiError{code=NotFound exception=RegistryPolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, &errorsGoldenECRException{code: cerrors.NotFound, r0: "RegistryPolicyNotFoundException"})
	})
	reason("Handler.writeLayerPartErr apiError{code=NotFound exception=RepositoryNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, &errorsGoldenECRException{code: cerrors.NotFound, r0: "RepositoryNotFoundException"})
	})
	reason("Handler.writeLayerPartErr apiError{code=NotFound exception=RepositoryPolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, &errorsGoldenECRException{code: cerrors.NotFound, r0: "RepositoryPolicyNotFoundException"})
	})
	reason("Handler.writeLayerPartErr apiError{code=NotFound exception=ScanNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, &errorsGoldenECRException{code: cerrors.NotFound, r0: "ScanNotFoundException"})
	})
	reason("Handler.writeLayerPartErr apiError{code=NotFound exception=TemplateNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, &errorsGoldenECRException{code: cerrors.NotFound, r0: "TemplateNotFoundException"})
	})
	reason("Handler.writeLayerPartErr apiError{code=NotFound exception=UploadNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, &errorsGoldenECRException{code: cerrors.NotFound, r0: "UploadNotFoundException"})
	})
	reason("Handler.writeLayerPartErr apiError{code=AlreadyExists exception=ImageAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, &errorsGoldenECRException{code: cerrors.AlreadyExists, r0: "ImageAlreadyExistsException"})
	})
	reason("Handler.writeLayerPartErr apiError{code=AlreadyExists exception=PullThroughCacheRuleAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, &errorsGoldenECRException{code: cerrors.AlreadyExists, r0: "PullThroughCacheRuleAlreadyExistsException"})
	})
	reason("Handler.writeLayerPartErr apiError{code=AlreadyExists exception=TemplateAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, &errorsGoldenECRException{code: cerrors.AlreadyExists, r0: "TemplateAlreadyExistsException"})
	})
	reason("Handler.writeLayerPartErr apiError{code=InvalidArgument exception=ImageDigestDoesNotMatchException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "ImageDigestDoesNotMatchException"})
	})
	reason("Handler.writeLayerPartErr apiError{code=InvalidArgument exception=InvalidLayerException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "InvalidLayerException"})
	})
	reason("Handler.writeLayerPartErr apiError{code=InvalidArgument exception=LayerInaccessibleException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "LayerInaccessibleException"})
	})
	reason("Handler.writeLayerPartErr apiError{code=InvalidArgument exception=LifecyclePolicyPreviewInProgressException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "LifecyclePolicyPreviewInProgressException"})
	})
	reason("Handler.writeLayerPartErr apiError{code=InvalidArgument exception=LimitExceededException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "LimitExceededException"})
	})
	reason("refuseReference apiError{code=NotFound exception=ImageNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		refuseReference(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "ImageNotFoundException"}, "digest")
	})
	reason("refuseReference apiError{code=NotFound exception=LayersNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		refuseReference(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "LayersNotFoundException"}, "digest")
	})
	reason("refuseReference apiError{code=NotFound exception=LifecyclePolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		refuseReference(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "LifecyclePolicyNotFoundException"}, "digest")
	})
	reason("refuseReference apiError{code=NotFound exception=LifecyclePolicyPreviewNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		refuseReference(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "LifecyclePolicyPreviewNotFoundException"}, "digest")
	})
	reason("refuseReference apiError{code=NotFound exception=PullThroughCacheRuleNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		refuseReference(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "PullThroughCacheRuleNotFoundException"}, "digest")
	})
	reason("refuseReference apiError{code=NotFound exception=RegistryPolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		refuseReference(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "RegistryPolicyNotFoundException"}, "digest")
	})
	reason("refuseReference apiError{code=NotFound exception=RepositoryNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		refuseReference(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "RepositoryNotFoundException"}, "digest")
	})
	reason("refuseReference apiError{code=NotFound exception=RepositoryPolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		refuseReference(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "RepositoryPolicyNotFoundException"}, "digest")
	})
	reason("refuseReference apiError{code=NotFound exception=ScanNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		refuseReference(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "ScanNotFoundException"}, "digest")
	})
	reason("refuseReference apiError{code=NotFound exception=TemplateNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		refuseReference(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "TemplateNotFoundException"}, "digest")
	})
	reason("refuseReference apiError{code=NotFound exception=UploadNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		refuseReference(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "UploadNotFoundException"}, "digest")
	})
	reason("refuseReference apiError{code=AlreadyExists exception=ImageAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		refuseReference(w, &errorsGoldenECRException{code: cerrors.AlreadyExists, r0: "ImageAlreadyExistsException"}, "digest")
	})
	reason("refuseReference apiError{code=AlreadyExists exception=PullThroughCacheRuleAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		refuseReference(w, &errorsGoldenECRException{code: cerrors.AlreadyExists, r0: "PullThroughCacheRuleAlreadyExistsException"}, "digest")
	})
	reason("refuseReference apiError{code=AlreadyExists exception=TemplateAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		refuseReference(w, &errorsGoldenECRException{code: cerrors.AlreadyExists, r0: "TemplateAlreadyExistsException"}, "digest")
	})
	reason("refuseReference apiError{code=InvalidArgument exception=ImageDigestDoesNotMatchException}", func(w http.ResponseWriter, r *http.Request) {
		refuseReference(w, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "ImageDigestDoesNotMatchException"}, "digest")
	})
	reason("refuseReference apiError{code=InvalidArgument exception=InvalidLayerException}", func(w http.ResponseWriter, r *http.Request) {
		refuseReference(w, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "InvalidLayerException"}, "digest")
	})
	reason("refuseReference apiError{code=InvalidArgument exception=InvalidLayerPartException}", func(w http.ResponseWriter, r *http.Request) {
		refuseReference(w, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "InvalidLayerPartException"}, "digest")
	})
	reason("refuseReference apiError{code=InvalidArgument exception=LayerInaccessibleException}", func(w http.ResponseWriter, r *http.Request) {
		refuseReference(w, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "LayerInaccessibleException"}, "digest")
	})
	reason("refuseReference apiError{code=InvalidArgument exception=LifecyclePolicyPreviewInProgressException}", func(w http.ResponseWriter, r *http.Request) {
		refuseReference(w, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "LifecyclePolicyPreviewInProgressException"}, "digest")
	})
	reason("refuseReference apiError{code=InvalidArgument exception=LimitExceededException}", func(w http.ResponseWriter, r *http.Request) {
		refuseReference(w, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "LimitExceededException"}, "digest")
	})
	reason("writeBackendErr apiError{code=NotFound exception=ImageNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "ImageNotFoundException"})
	})
	reason("writeBackendErr apiError{code=NotFound exception=LayersNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "LayersNotFoundException"})
	})
	reason("writeBackendErr apiError{code=NotFound exception=LifecyclePolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "LifecyclePolicyNotFoundException"})
	})
	reason("writeBackendErr apiError{code=NotFound exception=LifecyclePolicyPreviewNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "LifecyclePolicyPreviewNotFoundException"})
	})
	reason("writeBackendErr apiError{code=NotFound exception=PullThroughCacheRuleNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "PullThroughCacheRuleNotFoundException"})
	})
	reason("writeBackendErr apiError{code=NotFound exception=RegistryPolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "RegistryPolicyNotFoundException"})
	})
	reason("writeBackendErr apiError{code=NotFound exception=RepositoryNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "RepositoryNotFoundException"})
	})
	reason("writeBackendErr apiError{code=NotFound exception=RepositoryPolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "RepositoryPolicyNotFoundException"})
	})
	reason("writeBackendErr apiError{code=NotFound exception=ScanNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "ScanNotFoundException"})
	})
	reason("writeBackendErr apiError{code=NotFound exception=TemplateNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "TemplateNotFoundException"})
	})
	reason("writeBackendErr apiError{code=NotFound exception=UploadNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "UploadNotFoundException"})
	})
	reason("writeBackendErr apiError{code=AlreadyExists exception=ImageAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, &errorsGoldenECRException{code: cerrors.AlreadyExists, r0: "ImageAlreadyExistsException"})
	})
	reason("writeBackendErr apiError{code=AlreadyExists exception=PullThroughCacheRuleAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, &errorsGoldenECRException{code: cerrors.AlreadyExists, r0: "PullThroughCacheRuleAlreadyExistsException"})
	})
	reason("writeBackendErr apiError{code=AlreadyExists exception=TemplateAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, &errorsGoldenECRException{code: cerrors.AlreadyExists, r0: "TemplateAlreadyExistsException"})
	})
	reason("writeBackendErr apiError{code=InvalidArgument exception=ImageDigestDoesNotMatchException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "ImageDigestDoesNotMatchException"})
	})
	reason("writeBackendErr apiError{code=InvalidArgument exception=InvalidLayerException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "InvalidLayerException"})
	})
	reason("writeBackendErr apiError{code=InvalidArgument exception=InvalidLayerPartException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "InvalidLayerPartException"})
	})
	reason("writeBackendErr apiError{code=InvalidArgument exception=LayerInaccessibleException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "LayerInaccessibleException"})
	})
	reason("writeBackendErr apiError{code=InvalidArgument exception=LifecyclePolicyPreviewInProgressException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "LifecyclePolicyPreviewInProgressException"})
	})
	reason("writeBackendErr apiError{code=InvalidArgument exception=LimitExceededException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "LimitExceededException"})
	})
	reason("writeErr apiError{code=NotFound exception=ImageNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "ImageNotFoundException"})
	})
	reason("writeErr apiError{code=NotFound exception=LayersNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "LayersNotFoundException"})
	})
	reason("writeErr apiError{code=NotFound exception=LifecyclePolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "LifecyclePolicyNotFoundException"})
	})
	reason("writeErr apiError{code=NotFound exception=LifecyclePolicyPreviewNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "LifecyclePolicyPreviewNotFoundException"})
	})
	reason("writeErr apiError{code=NotFound exception=PullThroughCacheRuleNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "PullThroughCacheRuleNotFoundException"})
	})
	reason("writeErr apiError{code=NotFound exception=RegistryPolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "RegistryPolicyNotFoundException"})
	})
	reason("writeErr apiError{code=NotFound exception=RepositoryNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "RepositoryNotFoundException"})
	})
	reason("writeErr apiError{code=NotFound exception=RepositoryPolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "RepositoryPolicyNotFoundException"})
	})
	reason("writeErr apiError{code=NotFound exception=ScanNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "ScanNotFoundException"})
	})
	reason("writeErr apiError{code=NotFound exception=TemplateNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "TemplateNotFoundException"})
	})
	reason("writeErr apiError{code=NotFound exception=UploadNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "UploadNotFoundException"})
	})
	reason("writeErr apiError{code=AlreadyExists exception=ImageAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECRException{code: cerrors.AlreadyExists, r0: "ImageAlreadyExistsException"})
	})
	reason("writeErr apiError{code=AlreadyExists exception=PullThroughCacheRuleAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECRException{code: cerrors.AlreadyExists, r0: "PullThroughCacheRuleAlreadyExistsException"})
	})
	reason("writeErr apiError{code=AlreadyExists exception=TemplateAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECRException{code: cerrors.AlreadyExists, r0: "TemplateAlreadyExistsException"})
	})
	reason("writeErr apiError{code=InvalidArgument exception=ImageDigestDoesNotMatchException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "ImageDigestDoesNotMatchException"})
	})
	reason("writeErr apiError{code=InvalidArgument exception=InvalidLayerException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "InvalidLayerException"})
	})
	reason("writeErr apiError{code=InvalidArgument exception=InvalidLayerPartException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "InvalidLayerPartException"})
	})
	reason("writeErr apiError{code=InvalidArgument exception=LayerInaccessibleException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "LayerInaccessibleException"})
	})
	reason("writeErr apiError{code=InvalidArgument exception=LifecyclePolicyPreviewInProgressException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "LifecyclePolicyPreviewInProgressException"})
	})
	reason("writeErr apiError{code=InvalidArgument exception=LimitExceededException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "LimitExceededException"})
	})
	reason("writePutErr apiError{code=NotFound exception=ImageNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "ImageNotFoundException"}, "repo", "tag")
	})
	reason("writePutErr apiError{code=NotFound exception=LayersNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "LayersNotFoundException"}, "repo", "tag")
	})
	reason("writePutErr apiError{code=NotFound exception=LifecyclePolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "LifecyclePolicyNotFoundException"}, "repo", "tag")
	})
	reason("writePutErr apiError{code=NotFound exception=LifecyclePolicyPreviewNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "LifecyclePolicyPreviewNotFoundException"}, "repo", "tag")
	})
	reason("writePutErr apiError{code=NotFound exception=PullThroughCacheRuleNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "PullThroughCacheRuleNotFoundException"}, "repo", "tag")
	})
	reason("writePutErr apiError{code=NotFound exception=RegistryPolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "RegistryPolicyNotFoundException"}, "repo", "tag")
	})
	reason("writePutErr apiError{code=NotFound exception=RepositoryNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "RepositoryNotFoundException"}, "repo", "tag")
	})
	reason("writePutErr apiError{code=NotFound exception=RepositoryPolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "RepositoryPolicyNotFoundException"}, "repo", "tag")
	})
	reason("writePutErr apiError{code=NotFound exception=ScanNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "ScanNotFoundException"}, "repo", "tag")
	})
	reason("writePutErr apiError{code=NotFound exception=TemplateNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "TemplateNotFoundException"}, "repo", "tag")
	})
	reason("writePutErr apiError{code=NotFound exception=UploadNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "UploadNotFoundException"}, "repo", "tag")
	})
	reason("writePutErr apiError{code=AlreadyExists exception=ImageAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, &errorsGoldenECRException{code: cerrors.AlreadyExists, r0: "ImageAlreadyExistsException"}, "repo", "tag")
	})
	reason("writePutErr apiError{code=AlreadyExists exception=PullThroughCacheRuleAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, &errorsGoldenECRException{code: cerrors.AlreadyExists, r0: "PullThroughCacheRuleAlreadyExistsException"}, "repo", "tag")
	})
	reason("writePutErr apiError{code=AlreadyExists exception=TemplateAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, &errorsGoldenECRException{code: cerrors.AlreadyExists, r0: "TemplateAlreadyExistsException"}, "repo", "tag")
	})
	reason("writePutErr apiError{code=InvalidArgument exception=ImageDigestDoesNotMatchException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "ImageDigestDoesNotMatchException"}, "repo", "tag")
	})
	reason("writePutErr apiError{code=InvalidArgument exception=InvalidLayerException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "InvalidLayerException"}, "repo", "tag")
	})
	reason("writePutErr apiError{code=InvalidArgument exception=InvalidLayerPartException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "InvalidLayerPartException"}, "repo", "tag")
	})
	reason("writePutErr apiError{code=InvalidArgument exception=LayerInaccessibleException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "LayerInaccessibleException"}, "repo", "tag")
	})
	reason("writePutErr apiError{code=InvalidArgument exception=LifecyclePolicyPreviewInProgressException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "LifecyclePolicyPreviewInProgressException"}, "repo", "tag")
	})
	reason("writePutErr apiError{code=InvalidArgument exception=LimitExceededException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "LimitExceededException"}, "repo", "tag")
	})
	reason("writePutImageErr apiError{code=NotFound exception=ImageNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "ImageNotFoundException"})
	})
	reason("writePutImageErr apiError{code=NotFound exception=LayersNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "LayersNotFoundException"})
	})
	reason("writePutImageErr apiError{code=NotFound exception=LifecyclePolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "LifecyclePolicyNotFoundException"})
	})
	reason("writePutImageErr apiError{code=NotFound exception=LifecyclePolicyPreviewNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "LifecyclePolicyPreviewNotFoundException"})
	})
	reason("writePutImageErr apiError{code=NotFound exception=PullThroughCacheRuleNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "PullThroughCacheRuleNotFoundException"})
	})
	reason("writePutImageErr apiError{code=NotFound exception=RegistryPolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "RegistryPolicyNotFoundException"})
	})
	reason("writePutImageErr apiError{code=NotFound exception=RepositoryNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "RepositoryNotFoundException"})
	})
	reason("writePutImageErr apiError{code=NotFound exception=RepositoryPolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "RepositoryPolicyNotFoundException"})
	})
	reason("writePutImageErr apiError{code=NotFound exception=ScanNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "ScanNotFoundException"})
	})
	reason("writePutImageErr apiError{code=NotFound exception=TemplateNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "TemplateNotFoundException"})
	})
	reason("writePutImageErr apiError{code=NotFound exception=UploadNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, &errorsGoldenECRException{code: cerrors.NotFound, r0: "UploadNotFoundException"})
	})
	reason("writePutImageErr apiError{code=AlreadyExists exception=ImageAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, &errorsGoldenECRException{code: cerrors.AlreadyExists, r0: "ImageAlreadyExistsException"})
	})
	reason("writePutImageErr apiError{code=AlreadyExists exception=PullThroughCacheRuleAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, &errorsGoldenECRException{code: cerrors.AlreadyExists, r0: "PullThroughCacheRuleAlreadyExistsException"})
	})
	reason("writePutImageErr apiError{code=AlreadyExists exception=TemplateAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, &errorsGoldenECRException{code: cerrors.AlreadyExists, r0: "TemplateAlreadyExistsException"})
	})
	reason("writePutImageErr apiError{code=InvalidArgument exception=ImageDigestDoesNotMatchException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "ImageDigestDoesNotMatchException"})
	})
	reason("writePutImageErr apiError{code=InvalidArgument exception=InvalidLayerException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "InvalidLayerException"})
	})
	reason("writePutImageErr apiError{code=InvalidArgument exception=InvalidLayerPartException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "InvalidLayerPartException"})
	})
	reason("writePutImageErr apiError{code=InvalidArgument exception=LayerInaccessibleException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "LayerInaccessibleException"})
	})
	reason("writePutImageErr apiError{code=InvalidArgument exception=LifecyclePolicyPreviewInProgressException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "LifecyclePolicyPreviewInProgressException"})
	})
	reason("writePutImageErr apiError{code=InvalidArgument exception=LimitExceededException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, &errorsGoldenECRException{code: cerrors.InvalidArgument, r0: "LimitExceededException"})
	})
	pair("awsjson.WriteError 400 EmptyUploadException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "EmptyUploadException", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 ImageNotFoundException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ImageNotFoundException", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 ImageTagAlreadyExistsException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "ImageTagAlreadyExistsException", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 InvalidParameterException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 LayerAlreadyExistsException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "LayerAlreadyExistsException", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 LifecyclePolicyNotFoundException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "LifecyclePolicyNotFoundException", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 LimitExceededException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.ResourceExhausted, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 RepositoryAlreadyExistsException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 RepositoryNotEmptyException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 RepositoryNotFoundException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 ServerException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ServerException", servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 400 UnknownOperationException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Unimplemented, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteError 500 ServerException", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Internal, servetest.ErrorGoldenMessage))
	})
	pair("awsjson.WriteErrorFields 400 InvalidLayerPartException", func(w http.ResponseWriter, r *http.Request) {
		awsjson.WriteErrorFields(w, errorTable().Reasons[excInvalidLayerPart], servetest.ErrorGoldenMessage, nil)
	})
	pair("distribution.WriteError 400 BLOB_UPLOAD_INVALID", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.NewReason(cerrors.InvalidArgument, "BLOB_UPLOAD_INVALID", servetest.ErrorGoldenMessage))
	})
	pair("distribution.WriteError 400 DIGEST_INVALID", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.NewReason(cerrors.InvalidArgument, "DIGEST_INVALID", servetest.ErrorGoldenMessage))
	})
	pair("distribution.WriteError 400 MANIFEST_BLOB_UNKNOWN", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.NewReason(cerrors.InvalidArgument, "MANIFEST_BLOB_UNKNOWN", servetest.ErrorGoldenMessage))
	})
	pair("distribution.WriteError 400 MANIFEST_INVALID", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage))
	})
	pair("distribution.WriteError 400 PAGINATION_NUMBER_INVALID", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.NewReason(cerrors.InvalidArgument, "PAGINATION_NUMBER_INVALID", servetest.ErrorGoldenMessage))
	})
	pair("distribution.WriteError 400 TAG_INVALID", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.NewReason(cerrors.InvalidArgument, "TAG_INVALID", servetest.ErrorGoldenMessage))
	})
	pair("distribution.WriteError 400 UNKNOWN", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.NewReason(cerrors.InvalidArgument, "UNKNOWN", servetest.ErrorGoldenMessage))
	})
	pair("distribution.WriteError 401 UNAUTHORIZED", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.New(cerrors.Unauthenticated, servetest.ErrorGoldenMessage))
	})
	pair("distribution.WriteError 403 DENIED", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.New(cerrors.PermissionDenied, servetest.ErrorGoldenMessage))
	})
	pair("distribution.WriteError 404 MANIFEST_UNKNOWN", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.NewReason(cerrors.InvalidArgument, "MANIFEST_UNKNOWN", servetest.ErrorGoldenMessage))
	})
	pair("distribution.WriteError 404 NAME_UNKNOWN", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("distribution.WriteError 404 UNSUPPORTED", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.NewReason(cerrors.InvalidArgument, "UNSUPPORTED", servetest.ErrorGoldenMessage))
	})
	pair("distribution.WriteError 405 UNSUPPORTED", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.New(cerrors.Unimplemented, servetest.ErrorGoldenMessage))
	})
	pair("distribution.WriteError 413 SIZE_INVALID", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.NewReason(cerrors.InvalidArgument, "SIZE_INVALID", servetest.ErrorGoldenMessage))
	})
	pair("distribution.WriteError 416 BLOB_UPLOAD_INVALID", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.NewReason(cerrors.InvalidArgument, excInvalidLayerPart, servetest.ErrorGoldenMessage))
	})
	pair("writeS3Error 403 AccessDenied", func(w http.ResponseWriter, r *http.Request) {
		writeS3Error(w, 403, "AccessDenied", servetest.ErrorGoldenMessage)
	})
	pair("writeS3Error 404 NoSuchKey", func(w http.ResponseWriter, r *http.Request) {
		writeS3Error(w, 404, "NoSuchKey", servetest.ErrorGoldenMessage)
	})
	pair("writeS3Error 405 MethodNotAllowed", func(w http.ResponseWriter, r *http.Request) {
		writeS3Error(w, 405, "MethodNotAllowed", servetest.ErrorGoldenMessage)
	})
	pair("writeS3Error 500 InternalError", func(w http.ResponseWriter, r *http.Request) {
		writeS3Error(w, 500, "InternalError", servetest.ErrorGoldenMessage)
	})
	pair("writeUnsupported", func(w http.ResponseWriter, r *http.Request) { writeUnsupported(w) })

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
