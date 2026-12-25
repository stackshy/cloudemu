//go:build unix

package main

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

const (
	volumeBucket = "p07-volume"
	volumeKey    = "kept.txt"
	volumeBody   = "kept across docker rm"
)

// errBodyChanged means an object came back with other bytes than were put.
var errBodyChanged = errors.New("object body changed")

// TestPersistDockerVolumeRestart is row P07: the documented Docker setup, a
// named volume at /data with --persist --state-file /data/state.json, keeps
// state when the container is removed. The image runs as its own user, the
// state is saved on docker stop, docker rm -v removes the container (the named
// volume stays), and a new docker run on the same volume serves the object
// again. Docker mode only.
func TestPersistDockerVolumeRestart(t *testing.T) {
	inst := servetest.Start(t,
		servetest.WithLeg(servetest.LegAWS),
		servetest.WithProviders(servetest.AWS),
		servetest.WithVolume(),
		servetest.WithPersist("scheduled"),
	)

	ctx := t.Context()
	s3c := awsS3(inst)

	if _, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(volumeBucket)}); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}

	if _, err := s3c.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(volumeBucket), Key: aws.String(volumeKey), Body: strings.NewReader(volumeBody),
	}); err != nil {
		t.Fatalf("PutObject: %v", err)
	}

	inst.Restart(servetest.StopGraceful)

	gap := &servetest.Gap{Issues: []string{"B7"}, Symptom: `permission denied|NoSuchBucket`}

	servetest.Expect(t, gap, "P07", func() error {
		out, err := awsS3(inst).GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(volumeBucket), Key: aws.String(volumeKey)})
		if err != nil {
			return err
		}

		defer out.Body.Close()

		b, err := io.ReadAll(out.Body)
		if err != nil {
			return err
		}

		if string(b) != volumeBody {
			return fmt.Errorf("%w: %q, want %q", errBodyChanged, b, volumeBody)
		}

		return nil
	})
}
