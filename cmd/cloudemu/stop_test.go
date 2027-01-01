//go:build unix

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

const (
	// dockerStopGrace is how long docker stop waits before it kills the
	// container.
	dockerStopGrace = 10 * time.Second
	// openRequestSettle is how long an opened request gets to reach serve.
	openRequestSettle = 500 * time.Millisecond

	stopBucket = "kept-on-stop"
)

// TestStopWithOpenRequests: a graceful stop with the default timeouts, while a
// client holds a request open, is over before docker stop would kill the
// container, and the state is there after the restart. The bucket is made right
// before the stop, so only the final save can have it.
func TestStopWithOpenRequests(t *testing.T) {
	var rows []persistRow

	for _, strategy := range []string{"scheduled", "on-request", "on-shutdown"} {
		for _, open := range []struct {
			name string
			hold longRequest
			exit int
		}{
			{"sqs-long-poll", holdSQSReceive, 0},
			{"kubernetes-watch", holdWatch, 0},
			{"kubernetes-informer", holdInformer, 0},
			{"stalled-upload", holdTrickledUpload, 0},
			// Its client reads nothing, so serve cuts it off and says so.
			{"stalled-download", holdStoredDownload, 1},
		} {
			rows = append(rows, persistRow{
				label: strategy + "/" + open.name, leg: servetest.LegOther,
				run: func(t *testing.T, on servetest.Option) error {
					return stopKeepsState(t, servetest.Options(on, servetest.WithPersist(strategy)), open.hold, open.exit)
				},
			})
		}
	}

	runPersistRows(t, rows)
}

func stopKeepsState(t *testing.T, on servetest.Option, hold longRequest, wantExit int) error {
	inst := servetest.Start(t, on, servetest.WithProviders(servetest.AWS, servetest.K8s))

	held, release := context.WithCancel(t.Context())

	var wg sync.WaitGroup

	defer wg.Wait()
	defer release()

	if err := hold(held, inst, &wg); err != nil {
		return err
	}

	time.Sleep(openRequestSettle)

	if _, err := awsS3(inst).CreateBucket(held, &s3.CreateBucketInput{Bucket: aws.String(stopBucket)}); err != nil {
		return err
	}

	start := time.Now()
	exit := inst.Stop(servetest.StopGraceful)
	took := time.Since(start)

	release()

	if _, err := os.Stat(inst.StateFile); err != nil {
		return fmt.Errorf("no state file after the stop: %w\n%s", err, exit.Output)
	}

	inst.Restart(servetest.StopGraceful) // it has stopped already

	if _, err := awsS3(inst).HeadBucket(t.Context(), &s3.HeadBucketInput{Bucket: aws.String(stopBucket)}); err != nil {
		return fmt.Errorf("the bucket after the restart: %w\n%s", err, exit.Output)
	}

	if exit.Code != wantExit {
		return fmt.Errorf("%w: serve exited %d, want %d\n%s", errUnexpected, exit.Code, wantExit, exit.Output)
	}

	if took >= dockerStopGrace {
		return fmt.Errorf("%w: the stop took %s, want less than %s", errUnexpected, took, dockerStopGrace)
	}

	return nil
}

var errNotSynced = errors.New("the informer did not sync")

// holdInformer runs a client-go informer, which lists and then keeps a watch
// open.
func holdInformer(ctx context.Context, inst *servetest.Instance, wg *sync.WaitGroup) error {
	cfg, err := eksCluster(ctx, inst, "held-informer")
	if err != nil {
		return err
	}

	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return err
	}

	factory := informers.NewSharedInformerFactory(cs, 0)
	synced := factory.Core().V1().ConfigMaps().Informer().HasSynced

	factory.Start(ctx.Done())
	wg.Go(func() {
		<-ctx.Done()
		factory.Shutdown()
	})

	for deadline := time.Now().Add(dockerStopGrace); !synced(); time.Sleep(openRequestSettle / 10) {
		if time.Now().After(deadline) {
			return errNotSynced
		}
	}

	return nil
}

func holdStoredDownload(ctx context.Context, inst *servetest.Instance, wg *sync.WaitGroup) error {
	if err := putStalledObject(ctx, inst); err != nil {
		return err
	}

	return holdStalledDownload(ctx, inst, wg)
}
