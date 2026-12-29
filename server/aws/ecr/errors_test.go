package ecr

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

var updateErrorsGolden = flag.Bool("update", false, "rewrite testdata/errors.golden from what today's error writers answer")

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
	codes("refuseReference", func(w http.ResponseWriter, _ *http.Request, err error) { writeManifestErr(w, err) })
	codes("writeBackendErr", func(w http.ResponseWriter, r *http.Request, err error) { writeBackendErr(w, err) })
	codes("writeErr", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, err) })
	codes("writePresignedErr", func(w http.ResponseWriter, r *http.Request, err error) { writePresignedErr(w, err) })
	codes("writePutErr", func(w http.ResponseWriter, r *http.Request, err error) { writePutErr(w, err, "repo", "tag") })
	codes("writePutImageErr", func(w http.ResponseWriter, r *http.Request, err error) { writePutImageErr(w, err) })
	reason("Handler.writeLayerPartErr apiError{code=NotFound exception=ImageNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, cerrors.NewReason(cerrors.NotFound, "ImageNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeLayerPartErr apiError{code=NotFound exception=LayersNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, cerrors.NewReason(cerrors.NotFound, "LayersNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeLayerPartErr apiError{code=NotFound exception=LifecyclePolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, cerrors.NewReason(cerrors.NotFound, "LifecyclePolicyNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeLayerPartErr apiError{code=NotFound exception=LifecyclePolicyPreviewNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, cerrors.NewReason(cerrors.NotFound, "LifecyclePolicyPreviewNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeLayerPartErr apiError{code=NotFound exception=PullThroughCacheRuleNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, cerrors.NewReason(cerrors.NotFound, "PullThroughCacheRuleNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeLayerPartErr apiError{code=NotFound exception=RegistryPolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, cerrors.NewReason(cerrors.NotFound, "RegistryPolicyNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeLayerPartErr apiError{code=NotFound exception=RepositoryNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, cerrors.NewReason(cerrors.NotFound, "RepositoryNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeLayerPartErr apiError{code=NotFound exception=RepositoryPolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, cerrors.NewReason(cerrors.NotFound, "RepositoryPolicyNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeLayerPartErr apiError{code=NotFound exception=ScanNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, cerrors.NewReason(cerrors.NotFound, "ScanNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeLayerPartErr apiError{code=NotFound exception=TemplateNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, cerrors.NewReason(cerrors.NotFound, "TemplateNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeLayerPartErr apiError{code=NotFound exception=UploadNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, cerrors.NewReason(cerrors.NotFound, "UploadNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeLayerPartErr apiError{code=AlreadyExists exception=ImageAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, cerrors.NewReason(cerrors.AlreadyExists, "ImageAlreadyExistsException", servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeLayerPartErr apiError{code=AlreadyExists exception=PullThroughCacheRuleAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, cerrors.NewReason(cerrors.AlreadyExists, "PullThroughCacheRuleAlreadyExistsException", servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeLayerPartErr apiError{code=AlreadyExists exception=TemplateAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, cerrors.NewReason(cerrors.AlreadyExists, "TemplateAlreadyExistsException", servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeLayerPartErr apiError{code=InvalidArgument exception=ImageDigestDoesNotMatchException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, cerrors.NewReason(cerrors.InvalidArgument, "ImageDigestDoesNotMatchException", servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeLayerPartErr apiError{code=InvalidArgument exception=InvalidLayerException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, cerrors.NewReason(cerrors.InvalidArgument, "InvalidLayerException", servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeLayerPartErr apiError{code=InvalidArgument exception=LayerInaccessibleException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, cerrors.NewReason(cerrors.InvalidArgument, "LayerInaccessibleException", servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeLayerPartErr apiError{code=InvalidArgument exception=LifecyclePolicyPreviewInProgressException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, cerrors.NewReason(cerrors.InvalidArgument, "LifecyclePolicyPreviewInProgressException", servetest.ErrorGoldenMessage))
	})
	reason("Handler.writeLayerPartErr apiError{code=InvalidArgument exception=LimitExceededException}", func(w http.ResponseWriter, r *http.Request) {
		new(Handler).writeLayerPartErr(w, r, nil, nil, nil, cerrors.NewReason(cerrors.InvalidArgument, "LimitExceededException", servetest.ErrorGoldenMessage))
	})
	reason("refuseReference apiError{code=NotFound exception=ImageNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		// The provider reports an unknown child manifest as a missing reference.
		writeManifestErr(w, cerrors.NewReason(cerrors.InvalidArgument, crdriver.ECRReasonManifestBlobUnknown,
			"manifest digest is not in the repository").WithDetails(crdriver.MissingReference{Digest: "digest"}))
	})
	reason("refuseReference apiError{code=NotFound exception=LayersNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeManifestErr(w, cerrors.NewReason(cerrors.NotFound, "LayersNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("refuseReference apiError{code=NotFound exception=LifecyclePolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeManifestErr(w, cerrors.NewReason(cerrors.NotFound, "LifecyclePolicyNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("refuseReference apiError{code=NotFound exception=LifecyclePolicyPreviewNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeManifestErr(w, cerrors.NewReason(cerrors.NotFound, "LifecyclePolicyPreviewNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("refuseReference apiError{code=NotFound exception=PullThroughCacheRuleNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeManifestErr(w, cerrors.NewReason(cerrors.NotFound, "PullThroughCacheRuleNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("refuseReference apiError{code=NotFound exception=RegistryPolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeManifestErr(w, cerrors.NewReason(cerrors.NotFound, "RegistryPolicyNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("refuseReference apiError{code=NotFound exception=RepositoryNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeManifestErr(w, cerrors.NewReason(cerrors.NotFound, "RepositoryNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("refuseReference apiError{code=NotFound exception=RepositoryPolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeManifestErr(w, cerrors.NewReason(cerrors.NotFound, "RepositoryPolicyNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("refuseReference apiError{code=NotFound exception=ScanNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeManifestErr(w, cerrors.NewReason(cerrors.NotFound, "ScanNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("refuseReference apiError{code=NotFound exception=TemplateNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeManifestErr(w, cerrors.NewReason(cerrors.NotFound, "TemplateNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("refuseReference apiError{code=NotFound exception=UploadNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeManifestErr(w, cerrors.NewReason(cerrors.NotFound, "UploadNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("refuseReference apiError{code=AlreadyExists exception=ImageAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeManifestErr(w, cerrors.NewReason(cerrors.AlreadyExists, "ImageAlreadyExistsException", servetest.ErrorGoldenMessage))
	})
	reason("refuseReference apiError{code=AlreadyExists exception=PullThroughCacheRuleAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeManifestErr(w, cerrors.NewReason(cerrors.AlreadyExists, "PullThroughCacheRuleAlreadyExistsException", servetest.ErrorGoldenMessage))
	})
	reason("refuseReference apiError{code=AlreadyExists exception=TemplateAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeManifestErr(w, cerrors.NewReason(cerrors.AlreadyExists, "TemplateAlreadyExistsException", servetest.ErrorGoldenMessage))
	})
	reason("refuseReference apiError{code=InvalidArgument exception=ImageDigestDoesNotMatchException}", func(w http.ResponseWriter, r *http.Request) {
		writeManifestErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ImageDigestDoesNotMatchException", servetest.ErrorGoldenMessage))
	})
	reason("refuseReference apiError{code=InvalidArgument exception=InvalidLayerException}", func(w http.ResponseWriter, r *http.Request) {
		writeManifestErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidLayerException", servetest.ErrorGoldenMessage))
	})
	reason("refuseReference apiError{code=InvalidArgument exception=InvalidLayerPartException}", func(w http.ResponseWriter, r *http.Request) {
		writeManifestErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidLayerPartException", servetest.ErrorGoldenMessage))
	})
	reason("refuseReference apiError{code=InvalidArgument exception=LayerInaccessibleException}", func(w http.ResponseWriter, r *http.Request) {
		writeManifestErr(w, cerrors.NewReason(cerrors.InvalidArgument, "LayerInaccessibleException", servetest.ErrorGoldenMessage))
	})
	reason("refuseReference apiError{code=InvalidArgument exception=LifecyclePolicyPreviewInProgressException}", func(w http.ResponseWriter, r *http.Request) {
		writeManifestErr(w, cerrors.NewReason(cerrors.InvalidArgument, "LifecyclePolicyPreviewInProgressException", servetest.ErrorGoldenMessage))
	})
	reason("refuseReference apiError{code=InvalidArgument exception=LimitExceededException}", func(w http.ResponseWriter, r *http.Request) {
		writeManifestErr(w, cerrors.NewReason(cerrors.InvalidArgument, "LimitExceededException", servetest.ErrorGoldenMessage))
	})
	reason("writeBackendErr apiError{code=NotFound exception=ImageNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.NewReason(cerrors.NotFound, "ImageNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeBackendErr apiError{code=NotFound exception=LayersNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.NewReason(cerrors.NotFound, "LayersNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeBackendErr apiError{code=NotFound exception=LifecyclePolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.NewReason(cerrors.NotFound, "LifecyclePolicyNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeBackendErr apiError{code=NotFound exception=LifecyclePolicyPreviewNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.NewReason(cerrors.NotFound, "LifecyclePolicyPreviewNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeBackendErr apiError{code=NotFound exception=PullThroughCacheRuleNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.NewReason(cerrors.NotFound, "PullThroughCacheRuleNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeBackendErr apiError{code=NotFound exception=RegistryPolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.NewReason(cerrors.NotFound, "RegistryPolicyNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeBackendErr apiError{code=NotFound exception=RepositoryNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.NewReason(cerrors.NotFound, "RepositoryNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeBackendErr apiError{code=NotFound exception=RepositoryPolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.NewReason(cerrors.NotFound, "RepositoryPolicyNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeBackendErr apiError{code=NotFound exception=ScanNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.NewReason(cerrors.NotFound, "ScanNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeBackendErr apiError{code=NotFound exception=TemplateNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.NewReason(cerrors.NotFound, "TemplateNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeBackendErr apiError{code=NotFound exception=UploadNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.NewReason(cerrors.NotFound, "UploadNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeBackendErr apiError{code=AlreadyExists exception=ImageAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.NewReason(cerrors.AlreadyExists, "ImageAlreadyExistsException", servetest.ErrorGoldenMessage))
	})
	reason("writeBackendErr apiError{code=AlreadyExists exception=PullThroughCacheRuleAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.NewReason(cerrors.AlreadyExists, "PullThroughCacheRuleAlreadyExistsException", servetest.ErrorGoldenMessage))
	})
	reason("writeBackendErr apiError{code=AlreadyExists exception=TemplateAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.NewReason(cerrors.AlreadyExists, "TemplateAlreadyExistsException", servetest.ErrorGoldenMessage))
	})
	reason("writeBackendErr apiError{code=InvalidArgument exception=ImageDigestDoesNotMatchException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ImageDigestDoesNotMatchException", servetest.ErrorGoldenMessage))
	})
	reason("writeBackendErr apiError{code=InvalidArgument exception=InvalidLayerException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidLayerException", servetest.ErrorGoldenMessage))
	})
	reason("writeBackendErr apiError{code=InvalidArgument exception=InvalidLayerPartException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidLayerPartException", servetest.ErrorGoldenMessage))
	})
	reason("writeBackendErr apiError{code=InvalidArgument exception=LayerInaccessibleException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.NewReason(cerrors.InvalidArgument, "LayerInaccessibleException", servetest.ErrorGoldenMessage))
	})
	reason("writeBackendErr apiError{code=InvalidArgument exception=LifecyclePolicyPreviewInProgressException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.NewReason(cerrors.InvalidArgument, "LifecyclePolicyPreviewInProgressException", servetest.ErrorGoldenMessage))
	})
	reason("writeBackendErr apiError{code=InvalidArgument exception=LimitExceededException}", func(w http.ResponseWriter, r *http.Request) {
		writeBackendErr(w, cerrors.NewReason(cerrors.InvalidArgument, "LimitExceededException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=NotFound exception=ImageNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ImageNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=NotFound exception=LayersNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "LayersNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=NotFound exception=LifecyclePolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "LifecyclePolicyNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=NotFound exception=LifecyclePolicyPreviewNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "LifecyclePolicyPreviewNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=NotFound exception=PullThroughCacheRuleNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "PullThroughCacheRuleNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=NotFound exception=RegistryPolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "RegistryPolicyNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=NotFound exception=RepositoryNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "RepositoryNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=NotFound exception=RepositoryPolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "RepositoryPolicyNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=NotFound exception=ScanNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ScanNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=NotFound exception=TemplateNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "TemplateNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=NotFound exception=UploadNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "UploadNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=AlreadyExists exception=ImageAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "ImageAlreadyExistsException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=AlreadyExists exception=PullThroughCacheRuleAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "PullThroughCacheRuleAlreadyExistsException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=AlreadyExists exception=TemplateAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "TemplateAlreadyExistsException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=InvalidArgument exception=ImageDigestDoesNotMatchException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ImageDigestDoesNotMatchException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=InvalidArgument exception=InvalidLayerException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidLayerException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=InvalidArgument exception=InvalidLayerPartException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidLayerPartException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=InvalidArgument exception=LayerInaccessibleException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "LayerInaccessibleException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=InvalidArgument exception=LifecyclePolicyPreviewInProgressException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "LifecyclePolicyPreviewInProgressException", servetest.ErrorGoldenMessage))
	})
	reason("writeErr apiError{code=InvalidArgument exception=LimitExceededException}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "LimitExceededException", servetest.ErrorGoldenMessage))
	})
	reason("writePutErr apiError{code=NotFound exception=ImageNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, cerrors.NewReason(cerrors.NotFound, "ImageNotFoundException", servetest.ErrorGoldenMessage), "repo", "tag")
	})
	reason("writePutErr apiError{code=NotFound exception=LayersNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, cerrors.NewReason(cerrors.NotFound, "LayersNotFoundException", servetest.ErrorGoldenMessage), "repo", "tag")
	})
	reason("writePutErr apiError{code=NotFound exception=LifecyclePolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, cerrors.NewReason(cerrors.NotFound, "LifecyclePolicyNotFoundException", servetest.ErrorGoldenMessage), "repo", "tag")
	})
	reason("writePutErr apiError{code=NotFound exception=LifecyclePolicyPreviewNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, cerrors.NewReason(cerrors.NotFound, "LifecyclePolicyPreviewNotFoundException", servetest.ErrorGoldenMessage), "repo", "tag")
	})
	reason("writePutErr apiError{code=NotFound exception=PullThroughCacheRuleNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, cerrors.NewReason(cerrors.NotFound, "PullThroughCacheRuleNotFoundException", servetest.ErrorGoldenMessage), "repo", "tag")
	})
	reason("writePutErr apiError{code=NotFound exception=RegistryPolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, cerrors.NewReason(cerrors.NotFound, "RegistryPolicyNotFoundException", servetest.ErrorGoldenMessage), "repo", "tag")
	})
	reason("writePutErr apiError{code=NotFound exception=RepositoryNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, cerrors.NewReason(cerrors.NotFound, "RepositoryNotFoundException", servetest.ErrorGoldenMessage), "repo", "tag")
	})
	reason("writePutErr apiError{code=NotFound exception=RepositoryPolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, cerrors.NewReason(cerrors.NotFound, "RepositoryPolicyNotFoundException", servetest.ErrorGoldenMessage), "repo", "tag")
	})
	reason("writePutErr apiError{code=NotFound exception=ScanNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, cerrors.NewReason(cerrors.NotFound, "ScanNotFoundException", servetest.ErrorGoldenMessage), "repo", "tag")
	})
	reason("writePutErr apiError{code=NotFound exception=TemplateNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, cerrors.NewReason(cerrors.NotFound, "TemplateNotFoundException", servetest.ErrorGoldenMessage), "repo", "tag")
	})
	reason("writePutErr apiError{code=NotFound exception=UploadNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, cerrors.NewReason(cerrors.NotFound, "UploadNotFoundException", servetest.ErrorGoldenMessage), "repo", "tag")
	})
	reason("writePutErr apiError{code=AlreadyExists exception=ImageAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, cerrors.NewReason(cerrors.AlreadyExists, "ImageAlreadyExistsException", servetest.ErrorGoldenMessage), "repo", "tag")
	})
	reason("writePutErr apiError{code=AlreadyExists exception=PullThroughCacheRuleAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, cerrors.NewReason(cerrors.AlreadyExists, "PullThroughCacheRuleAlreadyExistsException", servetest.ErrorGoldenMessage), "repo", "tag")
	})
	reason("writePutErr apiError{code=AlreadyExists exception=TemplateAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, cerrors.NewReason(cerrors.AlreadyExists, "TemplateAlreadyExistsException", servetest.ErrorGoldenMessage), "repo", "tag")
	})
	reason("writePutErr apiError{code=InvalidArgument exception=ImageDigestDoesNotMatchException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ImageDigestDoesNotMatchException", servetest.ErrorGoldenMessage), "repo", "tag")
	})
	reason("writePutErr apiError{code=InvalidArgument exception=InvalidLayerException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidLayerException", servetest.ErrorGoldenMessage), "repo", "tag")
	})
	reason("writePutErr apiError{code=InvalidArgument exception=InvalidLayerPartException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidLayerPartException", servetest.ErrorGoldenMessage), "repo", "tag")
	})
	reason("writePutErr apiError{code=InvalidArgument exception=LayerInaccessibleException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, cerrors.NewReason(cerrors.InvalidArgument, "LayerInaccessibleException", servetest.ErrorGoldenMessage), "repo", "tag")
	})
	reason("writePutErr apiError{code=InvalidArgument exception=LifecyclePolicyPreviewInProgressException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, cerrors.NewReason(cerrors.InvalidArgument, "LifecyclePolicyPreviewInProgressException", servetest.ErrorGoldenMessage), "repo", "tag")
	})
	reason("writePutErr apiError{code=InvalidArgument exception=LimitExceededException}", func(w http.ResponseWriter, r *http.Request) {
		writePutErr(w, cerrors.NewReason(cerrors.InvalidArgument, "LimitExceededException", servetest.ErrorGoldenMessage), "repo", "tag")
	})
	reason("writePutImageErr apiError{code=NotFound exception=ImageNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, cerrors.NewReason(cerrors.NotFound, "ImageNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writePutImageErr apiError{code=NotFound exception=LayersNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, cerrors.NewReason(cerrors.NotFound, "LayersNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writePutImageErr apiError{code=NotFound exception=LifecyclePolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, cerrors.NewReason(cerrors.NotFound, "LifecyclePolicyNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writePutImageErr apiError{code=NotFound exception=LifecyclePolicyPreviewNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, cerrors.NewReason(cerrors.NotFound, "LifecyclePolicyPreviewNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writePutImageErr apiError{code=NotFound exception=PullThroughCacheRuleNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, cerrors.NewReason(cerrors.NotFound, "PullThroughCacheRuleNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writePutImageErr apiError{code=NotFound exception=RegistryPolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, cerrors.NewReason(cerrors.NotFound, "RegistryPolicyNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writePutImageErr apiError{code=NotFound exception=RepositoryNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, cerrors.NewReason(cerrors.NotFound, "RepositoryNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writePutImageErr apiError{code=NotFound exception=RepositoryPolicyNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, cerrors.NewReason(cerrors.NotFound, "RepositoryPolicyNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writePutImageErr apiError{code=NotFound exception=ScanNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, cerrors.NewReason(cerrors.NotFound, "ScanNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writePutImageErr apiError{code=NotFound exception=TemplateNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, cerrors.NewReason(cerrors.NotFound, "TemplateNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writePutImageErr apiError{code=NotFound exception=UploadNotFoundException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, cerrors.NewReason(cerrors.NotFound, "UploadNotFoundException", servetest.ErrorGoldenMessage))
	})
	reason("writePutImageErr apiError{code=AlreadyExists exception=ImageAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, cerrors.NewReason(cerrors.AlreadyExists, "ImageAlreadyExistsException", servetest.ErrorGoldenMessage))
	})
	reason("writePutImageErr apiError{code=AlreadyExists exception=PullThroughCacheRuleAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, cerrors.NewReason(cerrors.AlreadyExists, "PullThroughCacheRuleAlreadyExistsException", servetest.ErrorGoldenMessage))
	})
	reason("writePutImageErr apiError{code=AlreadyExists exception=TemplateAlreadyExistsException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, cerrors.NewReason(cerrors.AlreadyExists, "TemplateAlreadyExistsException", servetest.ErrorGoldenMessage))
	})
	reason("writePutImageErr apiError{code=InvalidArgument exception=ImageDigestDoesNotMatchException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ImageDigestDoesNotMatchException", servetest.ErrorGoldenMessage))
	})
	reason("writePutImageErr apiError{code=InvalidArgument exception=InvalidLayerException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidLayerException", servetest.ErrorGoldenMessage))
	})
	reason("writePutImageErr apiError{code=InvalidArgument exception=InvalidLayerPartException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidLayerPartException", servetest.ErrorGoldenMessage))
	})
	reason("writePutImageErr apiError{code=InvalidArgument exception=LayerInaccessibleException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, cerrors.NewReason(cerrors.InvalidArgument, "LayerInaccessibleException", servetest.ErrorGoldenMessage))
	})
	reason("writePutImageErr apiError{code=InvalidArgument exception=LifecyclePolicyPreviewInProgressException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, cerrors.NewReason(cerrors.InvalidArgument, "LifecyclePolicyPreviewInProgressException", servetest.ErrorGoldenMessage))
	})
	reason("writePutImageErr apiError{code=InvalidArgument exception=LimitExceededException}", func(w http.ResponseWriter, r *http.Request) {
		writePutImageErr(w, cerrors.NewReason(cerrors.InvalidArgument, "LimitExceededException", servetest.ErrorGoldenMessage))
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
