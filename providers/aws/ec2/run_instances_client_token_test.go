package ec2

import (
	"context"
	"sync"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// TestRunInstancesClientTokenConcurrent pins that two concurrent RunInstances
// carrying the same ClientToken provision exactly one instance set. The token
// check-and-reserve is atomic, so a race cannot double-provision. Run with -race.
func TestRunInstancesClientTokenConcurrent(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	cfg := defaultConfig()
	cfg.ClientToken = "shared-token"

	const goroutines = 8

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		results [][]driver.Instance
	)

	wg.Add(goroutines)

	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()

			got, err := m.RunInstances(ctx, cfg, 1)
			if err != nil {
				t.Errorf("RunInstances: %v", err)
				return
			}

			mu.Lock()
			results = append(results, got)
			mu.Unlock()
		}()
	}

	wg.Wait()

	// Every caller must observe the same single instance id.
	wantID := results[0][0].ID
	for _, r := range results {
		if len(r) != 1 || r[0].ID != wantID {
			t.Fatalf("caller saw instances %v, want exactly [%q]", instanceIDsOf(r), wantID)
		}
	}

	// The backend must hold exactly one instance, not one per goroutine.
	all, err := m.DescribeInstances(ctx, nil, nil)
	if err != nil {
		t.Fatalf("DescribeInstances: %v", err)
	}

	if len(all) != 1 {
		t.Fatalf("backend holds %d instances, want 1 (no double-provisioning)", len(all))
	}

	if all[0].ID != wantID {
		t.Fatalf("backend instance %q, want %q", all[0].ID, wantID)
	}
}

// TestRunInstancesClientTokenSequential pins that sequential retries with the
// same ClientToken keep returning the same instance set (idempotency), and that
// a different token provisions a distinct instance.
func TestRunInstancesClientTokenSequential(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	cfg := defaultConfig()
	cfg.ClientToken = "token-a"

	first, err := m.RunInstances(ctx, cfg, 1)
	if err != nil {
		t.Fatalf("RunInstances (first): %v", err)
	}

	retry, err := m.RunInstances(ctx, cfg, 1)
	if err != nil {
		t.Fatalf("RunInstances (retry): %v", err)
	}

	if len(retry) != 1 || retry[0].ID != first[0].ID {
		t.Fatalf("retry returned %v, want same as first %q", instanceIDsOf(retry), first[0].ID)
	}

	cfg.ClientToken = "token-b"

	other, err := m.RunInstances(ctx, cfg, 1)
	if err != nil {
		t.Fatalf("RunInstances (other token): %v", err)
	}

	if other[0].ID == first[0].ID {
		t.Fatal("a different ClientToken returned the same instance, want a new one")
	}

	all, err := m.DescribeInstances(ctx, nil, nil)
	if err != nil {
		t.Fatalf("DescribeInstances: %v", err)
	}

	if len(all) != 2 {
		t.Fatalf("backend holds %d instances, want 2", len(all))
	}
}

func TestRunInstancesClientTokenParameterMismatch(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	cfg := defaultConfig()
	cfg.ClientToken = "token-params"

	first, err := m.RunInstances(ctx, cfg, 1)
	if err != nil {
		t.Fatalf("RunInstances (first): %v", err)
	}

	retry, err := m.RunInstances(ctx, cfg, 1)
	if err != nil {
		t.Fatalf("RunInstances (identical retry): %v", err)
	}

	if len(retry) != 1 || retry[0].ID != first[0].ID {
		t.Fatalf("retry returned %v, want same as first %q", instanceIDsOf(retry), first[0].ID)
	}

	changed := cfg
	changed.InstanceType = "t3.small"

	_, err = m.RunInstances(ctx, changed, 1)
	if err == nil {
		t.Fatal("RunInstances with changed InstanceType and same ClientToken succeeded, want IdempotentParameterMismatch")
	}

	if !cerrors.IsInvalidArgument(err) || cerrors.ReasonOf(err) != reasonIdempotentParameterMismatch {
		t.Fatalf("err = %v (reason=%q), want InvalidArgument/%s", err, cerrors.ReasonOf(err), reasonIdempotentParameterMismatch)
	}

	all, err := m.DescribeInstances(ctx, nil, nil)
	if err != nil {
		t.Fatalf("DescribeInstances: %v", err)
	}

	if len(all) != 1 {
		t.Fatalf("backend holds %d instances, want 1", len(all))
	}
}

func instanceIDsOf(insts []driver.Instance) []string {
	ids := make([]string, len(insts))
	for i := range insts {
		ids[i] = insts[i].ID
	}

	return ids
}

type azSubnetResolver map[string]netdriver.SubnetInfo

func (r azSubnetResolver) DescribeSubnets(_ context.Context, ids []string) ([]netdriver.SubnetInfo, error) {
	if len(ids) == 0 {
		out := make([]netdriver.SubnetInfo, 0, len(r))
		for _, s := range r {
			out = append(out, s)
		}

		return out, nil
	}

	sub, ok := r[ids[0]]
	if !ok {
		return nil, nil
	}

	return []netdriver.SubnetInfo{sub}, nil
}

func TestRunInstancesClientTokenScopedByAZ(t *testing.T) {
	m := newTestMock()
	m.SetSubnetResolver(azSubnetResolver{
		"subnet-1a": {ID: "subnet-1a", VPCID: "vpc-1", AvailabilityZone: "us-east-1a"},
		"subnet-2a": {ID: "subnet-2a", VPCID: "vpc-1", AvailabilityZone: "us-east-1a"},
		"subnet-1b": {ID: "subnet-1b", VPCID: "vpc-1", AvailabilityZone: "us-east-1b"},
	})

	ctx := context.Background()

	cfgA := defaultConfig()
	cfgA.ClientToken = "az-token"
	cfgA.SubnetID = "subnet-1a"

	firstA, err := m.RunInstances(ctx, cfgA, 1)
	if err != nil {
		t.Fatalf("RunInstances (1a): %v", err)
	}

	cfgB := cfgA
	cfgB.SubnetID = "subnet-1b"

	firstB, err := m.RunInstances(ctx, cfgB, 1)
	if err != nil {
		t.Fatalf("RunInstances (1b with same token): %v", err)
	}

	if firstB[0].ID == firstA[0].ID {
		t.Fatalf("same token in different AZs returned same instance %q, want distinct instances", firstA[0].ID)
	}

	retryA, err := m.RunInstances(ctx, cfgA, 1)
	if err != nil {
		t.Fatalf("RunInstances (retry 1a): %v", err)
	}

	if retryA[0].ID != firstA[0].ID {
		t.Fatalf("retry in 1a returned %q, want %q", retryA[0].ID, firstA[0].ID)
	}

	cfgOtherSubnetSameAZ := cfgA
	cfgOtherSubnetSameAZ.SubnetID = "subnet-2a"

	_, err = m.RunInstances(ctx, cfgOtherSubnetSameAZ, 1)
	if !cerrors.IsInvalidArgument(err) || cerrors.ReasonOf(err) != reasonIdempotentParameterMismatch {
		t.Fatalf("same token in another subnet of same AZ: err = %v (reason=%q), want IdempotentParameterMismatch",
			err, cerrors.ReasonOf(err))
	}
}

func TestRunInstancesClientTokenBinaryUserDataMismatch(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	cfg := defaultConfig()
	cfg.ClientToken = "bin-userdata"
	cfg.UserData = "\xff"

	if _, err := m.RunInstances(ctx, cfg, 1); err != nil {
		t.Fatalf("RunInstances (first): %v", err)
	}

	changed := cfg
	changed.UserData = "\xfe"

	_, err := m.RunInstances(ctx, changed, 1)
	if !cerrors.IsInvalidArgument(err) || cerrors.ReasonOf(err) != reasonIdempotentParameterMismatch {
		t.Fatalf("changed non-UTF-8 UserData: err = %v (reason=%q), want IdempotentParameterMismatch",
			err, cerrors.ReasonOf(err))
	}
}

func TestRunInstancesClientTokenParamsSnapshot(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()

	cfg := defaultConfig()
	cfg.ClientToken = "snap-token"

	first, err := src.RunInstances(ctx, cfg, 1)
	if err != nil {
		t.Fatalf("RunInstances (first): %v", err)
	}

	seg, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatalf("Take snapshot: %v", err)
	}

	dst := newTestMock()
	if err := dst.Restore(ctx, seg); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	retry, err := dst.RunInstances(ctx, cfg, 1)
	if err != nil {
		t.Fatalf("RunInstances (retry after restore): %v", err)
	}

	if retry[0].ID != first[0].ID {
		t.Fatalf("retry after restore returned %q, want %q", retry[0].ID, first[0].ID)
	}

	changed := cfg
	changed.InstanceType = "t3.small"

	_, err = dst.RunInstances(ctx, changed, 1)
	if !cerrors.IsInvalidArgument(err) || cerrors.ReasonOf(err) != reasonIdempotentParameterMismatch {
		t.Fatalf("changed retry after restore: err = %v (reason=%q), want IdempotentParameterMismatch",
			err, cerrors.ReasonOf(err))
	}
}
