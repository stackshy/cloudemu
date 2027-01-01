package librarytest

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	serverlessdriver "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// Feature: Lambda-SQS Event Source Mapping Tests
func TestLambdaSQSTrigger(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	// 1. Create a Lambda function.
	var triggerCount int64
	p.Lambda.RegisterHandler("processor", func(_ context.Context, payload []byte) ([]byte, error) {
		atomic.AddInt64(&triggerCount, 1)
		return []byte("processed: " + string(payload)), nil
	})

	if _, err := p.Lambda.CreateFunction(ctx, serverlessdriver.FunctionConfig{
		Name: "processor", Runtime: "go1.x", Handler: "main",
	}); err != nil {
		t.Fatal(err)
	}

	// 2. Create SQS queue.
	q, err := p.SQS.CreateQueue(ctx, mqdriver.QueueConfig{Name: "trigger-queue"})
	if err != nil {
		t.Fatal(err)
	}

	// 3. Wire the trigger: SQS -> Lambda, via a real event source mapping.
	if _, err := p.Lambda.CreateEventSourceMapping(ctx, serverlessdriver.EventSourceMappingConfig{
		EventSourceArn: q.ARN, FunctionName: "processor", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	// 4. Send messages, Lambda should be invoked automatically.
	for i := 0; i < 5; i++ {
		if _, err := p.SQS.SendMessage(ctx, mqdriver.SendMessageInput{
			QueueURL: q.URL,
			Body:     "message-body",
		}); err != nil {
			t.Fatal(err)
		}
	}

	// 5. Verify Lambda was invoked 5 times, and each processed message was
	// deleted from the queue on success.
	if got := atomic.LoadInt64(&triggerCount); got != 5 {
		t.Errorf("expected 5 invocations, got %d", got)
	}

	info, err := p.SQS.GetQueueInfo(ctx, q.URL)
	if err != nil {
		t.Fatal(err)
	}

	if info.ApproxMessageCount != 0 {
		t.Errorf("expected 0 messages left in queue after successful processing, got %d", info.ApproxMessageCount)
	}
}

func TestLambdaSQSTriggerRemove(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	var triggerCount int64
	p.Lambda.RegisterHandler("remover", func(_ context.Context, _ []byte) ([]byte, error) {
		atomic.AddInt64(&triggerCount, 1)
		return nil, nil
	})

	if _, err := p.Lambda.CreateFunction(ctx, serverlessdriver.FunctionConfig{
		Name: "remover", Runtime: "go1.x", Handler: "main",
	}); err != nil {
		t.Fatal(err)
	}

	q, err := p.SQS.CreateQueue(ctx, mqdriver.QueueConfig{Name: "removable-trigger"})
	if err != nil {
		t.Fatal(err)
	}

	mapping, err := p.Lambda.CreateEventSourceMapping(ctx, serverlessdriver.EventSourceMappingConfig{
		EventSourceArn: q.ARN, FunctionName: "remover", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Send one message: the mapping fires.
	if _, err := p.SQS.SendMessage(ctx, mqdriver.SendMessageInput{QueueURL: q.URL, Body: "first"}); err != nil {
		t.Fatal(err)
	}

	if got := atomic.LoadInt64(&triggerCount); got != 1 {
		t.Errorf("expected 1 invocation, got %d", got)
	}

	// Remove the mapping.
	if err := p.Lambda.DeleteEventSourceMapping(ctx, mapping.UUID); err != nil {
		t.Fatal(err)
	}

	// Send another message: the mapping should NOT fire.
	if _, err := p.SQS.SendMessage(ctx, mqdriver.SendMessageInput{QueueURL: q.URL, Body: "second"}); err != nil {
		t.Fatal(err)
	}

	if got := atomic.LoadInt64(&triggerCount); got != 1 {
		t.Errorf("expected still 1 invocation after mapping removal, got %d", got)
	}
}

func TestAzureFunctionServiceBusTrigger(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAzure()

	q, err := p.ServiceBus.CreateQueue(ctx, mqdriver.QueueConfig{Name: "az-trigger-queue"})
	if err != nil {
		t.Fatal(err)
	}

	var received []string
	p.ServiceBus.SetTrigger(q.URL, func(_ string, msg mqdriver.Message) {
		received = append(received, msg.Body)
	})

	p.ServiceBus.SendMessage(ctx, mqdriver.SendMessageInput{QueueURL: q.URL, Body: "azure-msg-1"})
	p.ServiceBus.SendMessage(ctx, mqdriver.SendMessageInput{QueueURL: q.URL, Body: "azure-msg-2"})

	if len(received) != 2 {
		t.Errorf("expected 2 triggered messages, got %d", len(received))
	}
	if received[0] != "azure-msg-1" || received[1] != "azure-msg-2" {
		t.Errorf("unexpected messages: %v", received)
	}
}

func TestGCPCloudFunctionPubSubTrigger(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewGCP()

	q, err := p.PubSub.CreateQueue(ctx, mqdriver.QueueConfig{Name: "gcp-trigger-topic"})
	if err != nil {
		t.Fatal(err)
	}

	var received []string
	p.PubSub.SetTrigger(q.URL, func(_ string, msg mqdriver.Message) {
		received = append(received, msg.Body)
	})

	p.PubSub.SendMessage(ctx, mqdriver.SendMessageInput{QueueURL: q.URL, Body: "gcp-event-1"})
	p.PubSub.SendMessage(ctx, mqdriver.SendMessageInput{QueueURL: q.URL, Body: "gcp-event-2"})
	p.PubSub.SendMessage(ctx, mqdriver.SendMessageInput{QueueURL: q.URL, Body: "gcp-event-3"})

	if len(received) != 3 {
		t.Errorf("expected 3 triggered messages, got %d", len(received))
	}
}

// Serverless Enhancement Tests
func TestFunctionVersions(t *testing.T) {
	ctx := context.Background()
	awsP := cloudemu.NewAWS()
	azureP := cloudemu.NewAzure()
	gcpP := cloudemu.NewGCP()

	providers := []struct {
		name string
		d    serverlessdriver.Serverless
	}{
		{"AWS", awsP.Lambda},
		{"Azure", azureP.Functions},
		{"GCP", gcpP.CloudFunctions},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			_, err := p.d.CreateFunction(ctx, serverlessdriver.FunctionConfig{
				Name:    "version-func",
				Runtime: "go126",
				Handler: "main",
				Memory:  128,
				Timeout: 30,
			})
			if err != nil {
				t.Fatalf("CreateFunction: %v", err)
			}

			// Publish version
			v1, err := p.d.PublishVersion(ctx, "version-func", "first version")
			if err != nil {
				t.Fatalf("PublishVersion: %v", err)
			}
			if v1.Version != "1" {
				t.Errorf("expected version 1, got %s", v1.Version)
			}

			// Change the function so the next publish is a genuinely new
			// version (real AWS Lambda doesn't publish a version when code and
			// configuration are unchanged since the last one).
			if _, err := p.d.UpdateFunction(ctx, "version-func", serverlessdriver.FunctionConfig{
				Name:    "version-func",
				Runtime: "go126",
				Handler: "main",
				Memory:  256,
				Timeout: 60,
			}); err != nil {
				t.Fatalf("UpdateFunction: %v", err)
			}

			// Publish another
			v2, err := p.d.PublishVersion(ctx, "version-func", "second version")
			if err != nil {
				t.Fatalf("PublishVersion 2: %v", err)
			}
			if v2.Version != "2" {
				t.Errorf("expected version 2, got %s", v2.Version)
			}

			// List versions
			versions, err := p.d.ListVersions(ctx, "version-func")
			if err != nil {
				t.Fatalf("ListVersions: %v", err)
			}
			if len(versions) < 2 {
				t.Errorf("expected at least 2 versions, got %d", len(versions))
			}
		})
	}
}

func TestFunctionAliases(t *testing.T) {
	ctx := context.Background()
	awsP := cloudemu.NewAWS()
	azureP := cloudemu.NewAzure()
	gcpP := cloudemu.NewGCP()

	providers := []struct {
		name string
		d    serverlessdriver.Serverless
	}{
		{"AWS", awsP.Lambda},
		{"Azure", azureP.Functions},
		{"GCP", gcpP.CloudFunctions},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			_, err := p.d.CreateFunction(ctx, serverlessdriver.FunctionConfig{
				Name:    "alias-func",
				Runtime: "go126",
				Handler: "main",
				Memory:  128,
				Timeout: 30,
			})
			if err != nil {
				t.Fatalf("CreateFunction: %v", err)
			}

			v1, err := p.d.PublishVersion(ctx, "alias-func", "v1")
			if err != nil {
				t.Fatalf("PublishVersion: %v", err)
			}

			// Create alias
			alias, err := p.d.CreateAlias(ctx, serverlessdriver.AliasConfig{
				FunctionName:    "alias-func",
				Name:            "prod",
				FunctionVersion: v1.Version,
				Description:     "production alias",
			})
			if err != nil {
				t.Fatalf("CreateAlias: %v", err)
			}
			if alias.Name != "prod" {
				t.Errorf("expected alias name prod, got %s", alias.Name)
			}

			// Get alias
			gotAlias, err := p.d.GetAlias(ctx, "alias-func", "prod")
			if err != nil {
				t.Fatalf("GetAlias: %v", err)
			}
			if gotAlias.FunctionVersion != v1.Version {
				t.Errorf("expected version %s, got %s", v1.Version, gotAlias.FunctionVersion)
			}

			// Update alias
			v2, err := p.d.PublishVersion(ctx, "alias-func", "v2")
			if err != nil {
				t.Fatalf("PublishVersion v2: %v", err)
			}
			_, err = p.d.UpdateAlias(ctx, serverlessdriver.AliasConfig{
				FunctionName:    "alias-func",
				Name:            "prod",
				FunctionVersion: v2.Version,
			})
			if err != nil {
				t.Fatalf("UpdateAlias: %v", err)
			}

			gotAlias, err = p.d.GetAlias(ctx, "alias-func", "prod")
			if err != nil {
				t.Fatalf("GetAlias after update: %v", err)
			}
			if gotAlias.FunctionVersion != v2.Version {
				t.Errorf("expected updated version %s, got %s", v2.Version, gotAlias.FunctionVersion)
			}

			// List aliases
			aliases, err := p.d.ListAliases(ctx, "alias-func")
			if err != nil {
				t.Fatalf("ListAliases: %v", err)
			}
			if len(aliases) != 1 {
				t.Errorf("expected 1 alias, got %d", len(aliases))
			}

			// Delete alias
			err = p.d.DeleteAlias(ctx, "alias-func", "prod")
			if err != nil {
				t.Fatalf("DeleteAlias: %v", err)
			}
			_, err = p.d.GetAlias(ctx, "alias-func", "prod")
			if err == nil {
				t.Errorf("expected error after deleting alias, got nil")
			}
		})
	}
}

func TestLayers(t *testing.T) {
	ctx := context.Background()
	awsP := cloudemu.NewAWS()
	azureP := cloudemu.NewAzure()
	gcpP := cloudemu.NewGCP()

	providers := []struct {
		name string
		d    serverlessdriver.Serverless
	}{
		{"AWS", awsP.Lambda},
		{"Azure", azureP.Functions},
		{"GCP", gcpP.CloudFunctions},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			// Publish layer version 1
			lv1, err := p.d.PublishLayerVersion(ctx, serverlessdriver.LayerConfig{
				Name:               "my-layer",
				Description:        "first version",
				Content:            []byte("layer-content-v1"),
				CompatibleRuntimes: []string{"go1.x", "python3.9"},
			})
			if err != nil {
				t.Fatalf("PublishLayerVersion: %v", err)
			}
			if lv1.Version != 1 {
				t.Errorf("expected layer version 1, got %d", lv1.Version)
			}

			// Publish version 2
			lv2, err := p.d.PublishLayerVersion(ctx, serverlessdriver.LayerConfig{
				Name:               "my-layer",
				Description:        "second version",
				Content:            []byte("layer-content-v2"),
				CompatibleRuntimes: []string{"go1.x"},
			})
			if err != nil {
				t.Fatalf("PublishLayerVersion 2: %v", err)
			}
			if lv2.Version != 2 {
				t.Errorf("expected layer version 2, got %d", lv2.Version)
			}

			// Get layer version
			got, err := p.d.GetLayerVersion(ctx, "my-layer", 1)
			if err != nil {
				t.Fatalf("GetLayerVersion: %v", err)
			}
			if got.Description != "first version" {
				t.Errorf("expected description 'first version', got '%s'", got.Description)
			}

			// List layer versions
			versions, err := p.d.ListLayerVersions(ctx, "my-layer")
			if err != nil {
				t.Fatalf("ListLayerVersions: %v", err)
			}
			if len(versions) != 2 {
				t.Errorf("expected 2 layer versions, got %d", len(versions))
			}

			// List layers
			layers, err := p.d.ListLayers(ctx)
			if err != nil {
				t.Fatalf("ListLayers: %v", err)
			}
			if len(layers) < 1 {
				t.Errorf("expected at least 1 layer, got %d", len(layers))
			}

			// Delete layer version
			err = p.d.DeleteLayerVersion(ctx, "my-layer", 1)
			if err != nil {
				t.Fatalf("DeleteLayerVersion: %v", err)
			}
			_, err = p.d.GetLayerVersion(ctx, "my-layer", 1)
			if err == nil {
				t.Errorf("expected error after deleting layer version, got nil")
			}
		})
	}
}

func TestFunctionConcurrency(t *testing.T) {
	ctx := context.Background()
	awsP := cloudemu.NewAWS()
	azureP := cloudemu.NewAzure()
	gcpP := cloudemu.NewGCP()

	providers := []struct {
		name string
		d    serverlessdriver.Serverless
	}{
		{"AWS", awsP.Lambda},
		{"Azure", azureP.Functions},
		{"GCP", gcpP.CloudFunctions},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			_, err := p.d.CreateFunction(ctx, serverlessdriver.FunctionConfig{
				Name:    "conc-func",
				Runtime: "go126",
				Handler: "main",
				Memory:  128,
				Timeout: 30,
			})
			if err != nil {
				t.Fatalf("CreateFunction: %v", err)
			}

			// Put concurrency
			err = p.d.PutFunctionConcurrency(ctx, serverlessdriver.ConcurrencyConfig{
				FunctionName:                 "conc-func",
				ReservedConcurrentExecutions: 10,
			})
			if err != nil {
				t.Fatalf("PutFunctionConcurrency: %v", err)
			}

			// Get concurrency
			conc, err := p.d.GetFunctionConcurrency(ctx, "conc-func")
			if err != nil {
				t.Fatalf("GetFunctionConcurrency: %v", err)
			}
			if conc.ReservedConcurrentExecutions != 10 {
				t.Errorf("expected 10 reserved concurrency, got %d", conc.ReservedConcurrentExecutions)
			}

			// Delete concurrency
			err = p.d.DeleteFunctionConcurrency(ctx, "conc-func")
			if err != nil {
				t.Fatalf("DeleteFunctionConcurrency: %v", err)
			}

			conc, err = p.d.GetFunctionConcurrency(ctx, "conc-func")
			if err != nil {
				// NotFound after delete is acceptable
				return
			}
			if conc.ReservedConcurrentExecutions != 0 {
				t.Errorf("expected 0 after delete, got %d", conc.ReservedConcurrentExecutions)
			}
		})
	}
}

// Event Source Mapping Tests
func testEventSourceMapping(t *testing.T, ctx context.Context, d serverlessdriver.Serverless) {
	t.Helper()

	// Create a function first (needed for context but not enforced by the mock).
	_, err := d.CreateFunction(ctx, serverlessdriver.FunctionConfig{
		Name:    "esm-func",
		Runtime: "go126",
		Handler: "main",
		Memory:  128,
		Timeout: 30,
	})
	if err != nil {
		t.Fatalf("CreateFunction: %v", err)
	}

	// Error: missing function name.
	_, err = d.CreateEventSourceMapping(ctx, serverlessdriver.EventSourceMappingConfig{
		EventSourceArn: "arn:aws:sqs:us-east-1:123456789012:my-queue",
	})
	if !cerrors.IsInvalidArgument(err) {
		t.Errorf("expected InvalidArgument for empty function name, got %v", err)
	}

	// Error: missing event source ARN.
	_, err = d.CreateEventSourceMapping(ctx, serverlessdriver.EventSourceMappingConfig{
		FunctionName: "esm-func",
	})
	if !cerrors.IsInvalidArgument(err) {
		t.Errorf("expected InvalidArgument for empty event source ARN, got %v", err)
	}

	// Create an enabled mapping.
	mapping, err := d.CreateEventSourceMapping(ctx, serverlessdriver.EventSourceMappingConfig{
		FunctionName:     "esm-func",
		EventSourceArn:   "arn:aws:sqs:us-east-1:123456789012:my-queue",
		Enabled:          true,
		BatchSize:        5,
		StartingPosition: "LATEST",
	})
	if err != nil {
		t.Fatalf("CreateEventSourceMapping: %v", err)
	}
	if mapping.UUID == "" {
		t.Error("expected non-empty UUID")
	}
	if mapping.State != "Enabled" {
		t.Errorf("expected State=Enabled, got %s", mapping.State)
	}
	if mapping.BatchSize != 5 {
		t.Errorf("expected BatchSize=5, got %d", mapping.BatchSize)
	}
	if mapping.FunctionName != "esm-func" {
		t.Errorf("expected FunctionName=esm-func, got %s", mapping.FunctionName)
	}

	// Create a disabled mapping with default batch size.
	mapping2, err := d.CreateEventSourceMapping(ctx, serverlessdriver.EventSourceMappingConfig{
		FunctionName:   "esm-func",
		EventSourceArn: "arn:aws:sqs:us-east-1:123456789012:other-queue",
		Enabled:        false,
	})
	if err != nil {
		t.Fatalf("CreateEventSourceMapping (disabled): %v", err)
	}
	if mapping2.State != "Disabled" {
		t.Errorf("expected State=Disabled, got %s", mapping2.State)
	}
	if mapping2.BatchSize != 10 {
		t.Errorf("expected default BatchSize=10, got %d", mapping2.BatchSize)
	}

	// Get mapping.
	got, err := d.GetEventSourceMapping(ctx, mapping.UUID)
	if err != nil {
		t.Fatalf("GetEventSourceMapping: %v", err)
	}
	if got.UUID != mapping.UUID {
		t.Errorf("expected UUID=%s, got %s", mapping.UUID, got.UUID)
	}

	// Get nonexistent mapping.
	_, err = d.GetEventSourceMapping(ctx, "nonexistent-uuid")
	if !cerrors.IsNotFound(err) {
		t.Errorf("expected NotFound for missing mapping, got %v", err)
	}

	// List all mappings.
	all, err := d.ListEventSourceMappings(ctx, "")
	if err != nil {
		t.Fatalf("ListEventSourceMappings (all): %v", err)
	}
	if len(all) != 2 {
		t.Errorf("expected 2 mappings, got %d", len(all))
	}

	// List mappings filtered by function name.
	filtered, err := d.ListEventSourceMappings(ctx, "esm-func")
	if err != nil {
		t.Fatalf("ListEventSourceMappings (filtered): %v", err)
	}
	if len(filtered) != 2 {
		t.Errorf("expected 2 mappings for esm-func, got %d", len(filtered))
	}

	// List mappings for nonexistent function returns empty.
	empty, err := d.ListEventSourceMappings(ctx, "nonexistent-func")
	if err != nil {
		t.Fatalf("ListEventSourceMappings (nonexistent): %v", err)
	}
	if len(empty) != 0 {
		t.Errorf("expected 0 mappings for nonexistent function, got %d", len(empty))
	}

	// Update: disable the enabled mapping.
	updated, err := d.UpdateEventSourceMapping(ctx, mapping.UUID, serverlessdriver.EventSourceMappingConfig{
		Enabled: false,
	})
	if err != nil {
		t.Fatalf("UpdateEventSourceMapping (disable): %v", err)
	}
	if updated.State != "Disabled" {
		t.Errorf("expected State=Disabled after update, got %s", updated.State)
	}
	if updated.Enabled {
		t.Errorf("expected Enabled=false after update, got true")
	}

	// Update: re-enable and change batch size.
	updated2, err := d.UpdateEventSourceMapping(ctx, mapping.UUID, serverlessdriver.EventSourceMappingConfig{
		Enabled:   true,
		BatchSize: 20,
	})
	if err != nil {
		t.Fatalf("UpdateEventSourceMapping (re-enable): %v", err)
	}
	if updated2.State != "Enabled" {
		t.Errorf("expected State=Enabled, got %s", updated2.State)
	}
	if updated2.BatchSize != 20 {
		t.Errorf("expected BatchSize=20, got %d", updated2.BatchSize)
	}

	// Update nonexistent mapping.
	_, err = d.UpdateEventSourceMapping(ctx, "nonexistent-uuid", serverlessdriver.EventSourceMappingConfig{})
	if !cerrors.IsNotFound(err) {
		t.Errorf("expected NotFound for update on missing mapping, got %v", err)
	}

	// Delete mapping.
	err = d.DeleteEventSourceMapping(ctx, mapping.UUID)
	if err != nil {
		t.Fatalf("DeleteEventSourceMapping: %v", err)
	}

	// Verify deletion.
	_, err = d.GetEventSourceMapping(ctx, mapping.UUID)
	if !cerrors.IsNotFound(err) {
		t.Errorf("expected NotFound after delete, got %v", err)
	}

	// Delete nonexistent mapping.
	err = d.DeleteEventSourceMapping(ctx, "nonexistent-uuid")
	if !cerrors.IsNotFound(err) {
		t.Errorf("expected NotFound for deleting missing mapping, got %v", err)
	}

	// Verify only one mapping remains.
	remaining, err := d.ListEventSourceMappings(ctx, "")
	if err != nil {
		t.Fatalf("ListEventSourceMappings (remaining): %v", err)
	}
	if len(remaining) != 1 {
		t.Errorf("expected 1 remaining mapping, got %d", len(remaining))
	}
}

func TestEventSourceMappingAWS(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()
	testEventSourceMapping(t, ctx, p.Lambda)
}

func TestEventSourceMappingAzure(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAzure()
	testEventSourceMapping(t, ctx, p.Functions)
}

func TestEventSourceMappingGCP(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewGCP()
	testEventSourceMapping(t, ctx, p.CloudFunctions)
}
