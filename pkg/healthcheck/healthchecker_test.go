package healthcheck

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/italypaleale/ddup/pkg/config"
	"github.com/italypaleale/ddup/pkg/dns"
	"github.com/italypaleale/ddup/pkg/healthcheck/checker"
)

func TestHealthChecker_AllHealthy(t *testing.T) {
	// Create mock provider that should not error
	mockProvider := dns.NewMockProvider(false)

	// Create mock endpoints
	endpoints := []*config.ConfigEndpoint{
		{Name: "endpoint1", IP: "1.1.1.1"},
		{Name: "endpoint2", IP: "2.2.2.2"},
	}

	// Create mock health check results - all healthy
	results := []checker.Result{
		{Endpoint: endpoints[0], Healthy: true},
		{Endpoint: endpoints[1], Healthy: true},
	}

	// Create mock checker
	mockChecker := &checker.MockChecker{
		Domain:      "example.com",
		MaxAttempts: 2,
		Results:     results,
	}

	// Create the test HealthChecker
	hc := &HealthChecker{
		domainCheckers: map[string]*domainChecker{
			"example.com": {
				checker:    mockChecker,
				ttl:        60,
				healthyIPs: []string{}, // Start with empty to trigger DNS update
				failedIPs:  make(map[string]int),
				provider:   mockProvider,
			},
		},
	}

	// Run the check
	hc.checkAndUpdateDNS(t.Context())

	// Verify that healthy IPs were updated
	expectedIPs := []string{"1.1.1.1", "2.2.2.2"}
	actualIPs := hc.domainCheckers["example.com"].healthyIPs

	assert.ElementsMatch(t, expectedIPs, actualIPs, "Healthy IPs should match expected")
	assert.Empty(t, hc.domainCheckers["example.com"].failedIPs, "Expected no failed IPs")

	assert.Equal(t, 1, mockProvider.CallCount)
}

func TestHealthChecker_SomeUnhealthy(t *testing.T) {
	// Create mock provider that should not error
	mockProvider := dns.NewMockProvider(false)

	// Create mock endpoints
	endpoints := []*config.ConfigEndpoint{
		{Name: "endpoint1", IP: "1.1.1.1"},
		{Name: "endpoint2", IP: "2.2.2.2"},
		{Name: "endpoint3", IP: "3.3.3.3"},
	}

	// Create mock health check results - some unhealthy
	results := []checker.Result{
		{Endpoint: endpoints[0], Healthy: true},
		{Endpoint: endpoints[1], Healthy: false, Error: errors.New("connection failed")},
		{Endpoint: endpoints[2], Healthy: true},
	}

	// Create mock checker
	mockChecker := &checker.MockChecker{
		Domain:      "example.com",
		MaxAttempts: 2,
		Results:     results,
	}

	// Create the test HealthChecker
	hc := &HealthChecker{
		domainCheckers: map[string]*domainChecker{
			"example.com": {
				checker:    mockChecker,
				ttl:        60,
				healthyIPs: []string{}, // Start with empty to trigger DNS update
				failedIPs:  make(map[string]int),
				provider:   mockProvider,
			},
		},
	}

	// Run the check
	hc.checkAndUpdateDNS(t.Context())

	// Verify that only healthy IPs were included
	expectedIPs := []string{"1.1.1.1", "3.3.3.3"}
	actualIPs := hc.domainCheckers["example.com"].healthyIPs

	assert.ElementsMatch(t, expectedIPs, actualIPs, "Healthy IPs should match expected")
	assert.Len(t, hc.domainCheckers["example.com"].failedIPs, 1, "Expected 1 failed IP")
	assert.Equal(t, 1, hc.domainCheckers["example.com"].failedIPs["2.2.2.2"], "Expected failed IP 2.2.2.2 to have 1 attempt")

	assert.Equal(t, 1, mockProvider.CallCount)
}

func TestHealthChecker_RetryLogic(t *testing.T) {
	// Create mock provider that should not error
	mockProvider := dns.NewMockProvider(false)

	// Create mock endpoints
	endpoints := []*config.ConfigEndpoint{
		{Name: "endpoint1", IP: "1.1.1.1"},
		{Name: "endpoint2", IP: "2.2.2.2"},
	}

	// Create mock health check results - endpoint2 unhealthy
	results := []checker.Result{
		{Endpoint: endpoints[0], Healthy: true},
		{Endpoint: endpoints[1], Healthy: false, Error: errors.New("connection failed")},
	}

	// Create mock checker with max attempts of 3
	mockChecker := &checker.MockChecker{
		Domain:      "example.com",
		MaxAttempts: 3,
		Results:     results,
	}

	// Create the test HealthChecker with pre-existing healthy IPs (simulating previous state)
	hc := &HealthChecker{
		domainCheckers: map[string]*domainChecker{
			"example.com": {
				checker:    mockChecker,
				ttl:        60,
				healthyIPs: []string{"1.1.1.1", "2.2.2.2"}, // endpoint2 was previously healthy
				failedIPs:  make(map[string]int),
				provider:   mockProvider,
			},
		},
	}

	// First check - endpoint2 fails once but should still be considered healthy due to retry logic
	hc.checkAndUpdateDNS(t.Context())

	// Verify that both IPs are still considered healthy (retry logic)
	expectedIPs := []string{"1.1.1.1", "2.2.2.2"}
	actualIPs := hc.domainCheckers["example.com"].healthyIPs

	assert.ElementsMatch(t, expectedIPs, actualIPs, "After first failure: Healthy IPs should match expected")
	assert.Equal(t, 1, hc.domainCheckers["example.com"].failedIPs["2.2.2.2"], "Expected failed IP 2.2.2.2 to have 1 attempt")
	assert.Equal(t, 0, mockProvider.CallCount)

	// Second check - endpoint2 fails again
	hc.checkAndUpdateDNS(t.Context())
	assert.Len(t, hc.domainCheckers["example.com"].healthyIPs, 2, "After second failure: Expected 2 healthy IPs")
	assert.Equal(t, 2, hc.domainCheckers["example.com"].failedIPs["2.2.2.2"], "Expected failed IP 2.2.2.2 to have 2 attempts")
	assert.Equal(t, 0, mockProvider.CallCount)

	// Third check - endpoint2 fails a third time, should now be considered unhealthy
	hc.checkAndUpdateDNS(t.Context())
	assert.Len(t, hc.domainCheckers["example.com"].healthyIPs, 1, "After third failure: Expected 1 healthy IP")
	assert.Equal(t, "1.1.1.1", hc.domainCheckers["example.com"].healthyIPs[0], "Expected remaining healthy IP to be 1.1.1.1")
	assert.Equal(t, 3, hc.domainCheckers["example.com"].failedIPs["2.2.2.2"], "Expected failed IP 2.2.2.2 to have 3 attempts")
	assert.Equal(t, 1, mockProvider.CallCount)
}

func TestHealthChecker_AllUnhealthyNoUpdate(t *testing.T) {
	// Create mock provider that should not error
	mockProvider := dns.NewMockProvider(false)

	// Create mock endpoints
	endpoints := []*config.ConfigEndpoint{
		{Name: "endpoint1", IP: "1.1.1.1"},
		{Name: "endpoint2", IP: "2.2.2.2"},
	}

	// Create mock health check results - all unhealthy
	results := []checker.Result{
		{Endpoint: endpoints[0], Healthy: false, Error: errors.New("connection failed")},
		{Endpoint: endpoints[1], Healthy: false, Error: errors.New("connection failed")},
	}

	// Create mock checker
	mockChecker := &checker.MockChecker{
		Domain:      "example.com",
		MaxAttempts: 1, // Max attempts = 1 for immediate failure
		Results:     results,
	}

	// Create the test HealthChecker
	hc := &HealthChecker{
		domainCheckers: map[string]*domainChecker{
			"example.com": {
				checker:    mockChecker,
				ttl:        60,
				healthyIPs: []string{"1.1.1.1", "2.2.2.2"}, // Previously healthy
				failedIPs:  make(map[string]int),
				provider:   mockProvider,
			},
		},
	}

	// Run the check
	hc.checkAndUpdateDNS(t.Context())

	// Verify that healthy IPs were updated to empty (no healthy endpoints)
	assert.Empty(t, hc.domainCheckers["example.com"].healthyIPs, "Expected 0 healthy IPs when all endpoints are unhealthy")
	assert.Len(t, hc.domainCheckers["example.com"].failedIPs, 2, "Expected 2 failed IPs")

	// Nothing should have been updated
	assert.Equal(t, 0, mockProvider.CallCount)
}

func TestHealthChecker_DNSProviderError(t *testing.T) {
	// Create mock provider that should error
	mockProvider := dns.NewMockProvider(true)

	// Create mock endpoints
	endpoints := []*config.ConfigEndpoint{
		{Name: "endpoint1", IP: "1.1.1.1"},
	}

	// Create mock health check results - healthy
	results := []checker.Result{
		{Endpoint: endpoints[0], Healthy: true},
	}

	// Create mock checker
	mockChecker := &checker.MockChecker{
		Domain:      "example.com",
		MaxAttempts: 2,
		Results:     results,
	}

	// Create the test HealthChecker
	dc := &domainChecker{
		checker:    mockChecker,
		ttl:        60,
		healthyIPs: []string{}, // Start with empty to trigger DNS update
		failedIPs:  make(map[string]int),
		provider:   mockProvider,
	}
	hc := &HealthChecker{
		domainCheckers: map[string]*domainChecker{
			"example.com": dc,
		},
	}

	// Run the check
	hc.checkAndUpdateDNS(t.Context())

	// The error is reported, and the health of the endpoints is tracked anyway
	assert.Equal(t, 1, mockProvider.CallCount)
	assert.Equal(t, "Error updating DNS records: mock error", dc.lastError)
	assert.Equal(t, []string{"1.1.1.1"}, dc.healthyIPs)

	// The next check tries again, even if the published IPs did not change
	hc.checkAndUpdateDNS(t.Context())
	assert.Equal(t, 2, mockProvider.CallCount)
	assert.Equal(t, "Error updating DNS records: mock error", dc.lastError)

	// When the provider works again, the update goes through and the error is cleared
	mockProvider.ShouldError = false
	hc.checkAndUpdateDNS(t.Context())
	assert.Equal(t, 3, mockProvider.CallCount)
	assert.Equal(t, []string{"1.1.1.1"}, mockProvider.LastIPs)
	assert.Empty(t, dc.lastError)

	// Nothing changes any more, so DNS is left alone
	hc.checkAndUpdateDNS(t.Context())
	assert.Equal(t, 3, mockProvider.CallCount)
}

func TestHealthChecker_DNSProviderErrorKeepsTrackingHealth(t *testing.T) {
	mockProvider := dns.NewMockProvider(false)

	endpoints := []*config.ConfigEndpoint{
		{Name: "endpoint1", IP: "1.1.1.1"},
		{Name: "endpoint2", IP: "2.2.2.2"},
	}
	mockChecker := &checker.MockChecker{
		Domain:      "example.com",
		MaxAttempts: 2,
		Results: []checker.Result{
			{Endpoint: endpoints[0], Healthy: true},
			{Endpoint: endpoints[1], Healthy: true},
		},
	}
	dc := &domainChecker{
		checker:   mockChecker,
		ttl:       60,
		failedIPs: make(map[string]int),
		provider:  mockProvider,
	}
	hc := &HealthChecker{
		domainCheckers: map[string]*domainChecker{
			"example.com": dc,
		},
	}

	// Both endpoints are healthy and published
	hc.checkAndUpdateDNS(t.Context())
	assert.Equal(t, 1, mockProvider.CallCount)

	// The second endpoint fails while the provider is down
	mockProvider.ShouldError = true
	mockChecker.Results = []checker.Result{
		{Endpoint: endpoints[0], Healthy: true},
		{Endpoint: endpoints[1], Healthy: false, Error: errors.New("connection failed")},
	}

	// The first failure is still within the attempts, so the endpoint is healthy and nothing is published
	hc.checkAndUpdateDNS(t.Context())
	assert.Equal(t, 1, mockProvider.CallCount)
	assert.ElementsMatch(t, []string{"1.1.1.1", "2.2.2.2"}, dc.healthyIPs)
	assert.Equal(t, 1, dc.failedIPs["2.2.2.2"])

	// The second failure removes it, and the update fails
	hc.checkAndUpdateDNS(t.Context())
	assert.Equal(t, 2, mockProvider.CallCount)
	assert.Equal(t, []string{"1.1.1.1"}, mockProvider.LastIPs)
	assert.Equal(t, []string{"1.1.1.1"}, dc.healthyIPs, "the failing endpoint is not healthy any more, even if DNS could not be updated")
	assert.Equal(t, 2, dc.failedIPs["2.2.2.2"])
	assert.Equal(t, "Error updating DNS records: mock error", dc.lastError)

	// The provider works again, and the endpoint is removed from DNS
	mockProvider.ShouldError = false
	hc.checkAndUpdateDNS(t.Context())
	assert.Equal(t, 3, mockProvider.CallCount)
	assert.Equal(t, []string{"1.1.1.1"}, mockProvider.LastIPs)
	assert.Empty(t, dc.lastError)
}

func TestHealthChecker_NoChangeSkipsUpdate(t *testing.T) {
	// Create mock provider that should not error
	mockProvider := dns.NewMockProvider(false)

	// Create mock endpoints
	endpoints := []*config.ConfigEndpoint{
		{Name: "endpoint1", IP: "1.1.1.1"},
		{Name: "endpoint2", IP: "2.2.2.2"},
	}

	// Create mock health check results - all healthy
	results := []checker.Result{
		{Endpoint: endpoints[0], Healthy: true},
		{Endpoint: endpoints[1], Healthy: true},
	}

	// Create mock checker
	mockChecker := &checker.MockChecker{
		Domain:      "example.com",
		MaxAttempts: 2,
		Results:     results,
	}

	// Create the test HealthChecker with pre-existing healthy IPs matching the expected result
	hc := &HealthChecker{
		domainCheckers: map[string]*domainChecker{
			"example.com": {
				checker:    mockChecker,
				ttl:        60,
				healthyIPs: []string{"1.1.1.1", "2.2.2.2"}, // Same as what will be returned
				failedIPs:  make(map[string]int),
				provider:   mockProvider,
			},
		},
	}

	// Run the check
	hc.checkAndUpdateDNS(t.Context())

	// Verify that healthy IPs remain the same
	expectedIPs := []string{"1.1.1.1", "2.2.2.2"}
	actualIPs := hc.domainCheckers["example.com"].healthyIPs

	assert.Equal(t, 0, mockProvider.CallCount)
	assert.ElementsMatch(t, expectedIPs, actualIPs, "Healthy IPs should remain unchanged")
}

func TestHealthChecker_MultipleDomains(t *testing.T) {
	// Create mock providers
	mockProvider1 := dns.NewMockProvider(false)
	mockProvider2 := dns.NewMockProvider(false)

	// Create mock endpoints for domain 1
	endpoints1 := []*config.ConfigEndpoint{
		{Name: "endpoint1", IP: "1.1.1.1"},
		{Name: "endpoint2", IP: "2.2.2.2"},
	}

	// Create mock endpoints for domain 2
	endpoints2 := []*config.ConfigEndpoint{
		{Name: "endpoint3", IP: "3.3.3.3"},
	}

	// Create mock health check results for domain 1 - mixed results
	results1 := []checker.Result{
		{Endpoint: endpoints1[0], Healthy: true},
		{Endpoint: endpoints1[1], Healthy: false, Error: errors.New("connection failed")},
	}

	// Create mock health check results for domain 2 - all healthy
	results2 := []checker.Result{
		{Endpoint: endpoints2[0], Healthy: true},
	}

	// Create mock checkers
	mockChecker1 := &checker.MockChecker{
		Domain:      "example.com",
		MaxAttempts: 2,
		Results:     results1,
	}

	mockChecker2 := &checker.MockChecker{
		Domain:      "test.com",
		MaxAttempts: 2,
		Results:     results2,
	}

	// Create the test HealthChecker with multiple domain checkers
	hc := &HealthChecker{
		domainCheckers: map[string]*domainChecker{
			"example.com": {
				checker:    mockChecker1,
				ttl:        60,
				healthyIPs: []string{},
				failedIPs:  make(map[string]int),
				provider:   mockProvider1,
			},
			"test.com": {
				checker:    mockChecker2,
				ttl:        120,
				healthyIPs: []string{},
				failedIPs:  make(map[string]int),
				provider:   mockProvider2,
			},
		},
	}

	// Run the check
	hc.checkAndUpdateDNS(t.Context())

	// Verify domain 1 results - only healthy endpoint
	expectedIPs1 := []string{"1.1.1.1"}
	actualIPs1 := hc.domainCheckers["example.com"].healthyIPs

	assert.ElementsMatch(t, expectedIPs1, actualIPs1, "Domain 1: Healthy IPs should match expected")
	assert.Equal(t, 1, hc.domainCheckers["example.com"].failedIPs["2.2.2.2"], "Domain 1: Expected failed IP 2.2.2.2 to have 1 attempt")

	expectedIPs2 := []string{"3.3.3.3"}
	actualIPs2 := hc.domainCheckers["test.com"].healthyIPs
	assert.ElementsMatch(t, expectedIPs2, actualIPs2, "Domain 2: Healthy IPs should match expected")
	assert.Empty(t, hc.domainCheckers["test.com"].failedIPs, "Domain 2: Expected no failed IPs")

	assert.Equal(t, 1, mockProvider1.CallCount)
	assert.Equal(t, 1, mockProvider2.CallCount)
}

func TestHealthChecker_RecoverAfter(t *testing.T) {
	mockProvider := dns.NewMockProvider(false)
	endpoints := []*config.ConfigEndpoint{
		{Name: "endpoint1", IP: "1.1.1.1"},
		{Name: "endpoint2", IP: "2.2.2.2"},
	}
	mockChecker := &checker.MockChecker{
		Domain:       "example.com",
		MaxAttempts:  1,
		RecoverAfter: 3,
		Results: []checker.Result{
			{Endpoint: endpoints[0], Healthy: true},
			{Endpoint: endpoints[1], Healthy: false, Error: errors.New("down")},
		},
	}
	hc := &HealthChecker{
		domainCheckers: map[string]*domainChecker{
			"example.com": {
				checker:    mockChecker,
				ttl:        60,
				healthyIPs: []string{"1.1.1.1", "2.2.2.2"},
				failedIPs:  make(map[string]int),
				provider:   mockProvider,
			},
		},
	}
	dc := hc.domainCheckers["example.com"]

	// endpoint2 is removed after one failure
	hc.checkAndUpdateDNS(t.Context())
	assert.Equal(t, []string{"1.1.1.1"}, dc.healthyIPs)
	assert.Equal(t, 1, mockProvider.CallCount)

	// It comes back up, but is only re-added on the third consecutive success
	mockChecker.Results[1] = checker.Result{Endpoint: endpoints[1], Healthy: true}
	hc.checkAndUpdateDNS(t.Context())
	hc.checkAndUpdateDNS(t.Context())
	assert.Equal(t, []string{"1.1.1.1"}, dc.healthyIPs, "still recovering after 2 successes")
	assert.Equal(t, 1, mockProvider.CallCount)

	// A failure resets the counter
	mockChecker.Results[1] = checker.Result{Endpoint: endpoints[1], Healthy: false, Error: errors.New("down")}
	hc.checkAndUpdateDNS(t.Context())
	mockChecker.Results[1] = checker.Result{Endpoint: endpoints[1], Healthy: true}
	hc.checkAndUpdateDNS(t.Context())
	hc.checkAndUpdateDNS(t.Context())
	assert.Equal(t, []string{"1.1.1.1"}, dc.healthyIPs, "counter was reset by the failure")

	hc.checkAndUpdateDNS(t.Context())
	assert.ElementsMatch(t, []string{"1.1.1.1", "2.2.2.2"}, dc.healthyIPs)
	assert.Equal(t, 2, mockProvider.CallCount)
	assert.Empty(t, dc.failedIPs)
}

func TestHealthChecker_FirstRunIgnoresRecoverAfter(t *testing.T) {
	mockProvider := dns.NewMockProvider(false)
	ep := &config.ConfigEndpoint{Name: "endpoint1", IP: "1.1.1.1"}
	hc := &HealthChecker{
		domainCheckers: map[string]*domainChecker{
			"example.com": {
				checker:   &checker.MockChecker{Domain: "example.com", MaxAttempts: 2, RecoverAfter: 5, Results: []checker.Result{{Endpoint: ep, Healthy: true}}},
				ttl:       60,
				failedIPs: make(map[string]int),
				provider:  mockProvider,
			},
		},
	}
	hc.checkAndUpdateDNS(t.Context())
	assert.Equal(t, []string{"1.1.1.1"}, hc.domainCheckers["example.com"].healthyIPs)
}

func TestHealthChecker_ForceCheck(t *testing.T) {
	// Not running: no Run loop to handle the request
	var idle HealthChecker
	err := idle.ForceCheck(t.Context())
	require.ErrorIs(t, err, ErrNotRunning)

	mockProvider := dns.NewMockProvider(false)
	ep1 := &config.ConfigEndpoint{Name: "endpoint1", IP: "1.1.1.1"}
	mockChecker := &checker.MockChecker{Domain: "example.com", MaxAttempts: 2, Results: []checker.Result{{Endpoint: ep1, Healthy: true}}}
	hc := &HealthChecker{
		forceCh: make(chan forceRequest, 1),
		domainCheckers: map[string]*domainChecker{
			"example.com": {checker: mockChecker, ttl: 60, failedIPs: make(map[string]int), provider: mockProvider},
		},
	}

	ctx, cancel := context.WithCancel(t.Context())
	cfg := config.Get()
	prev := cfg.Interval
	cfg.Interval = time.Hour

	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		_ = hc.Run(ctx)
	}()
	t.Cleanup(func() {
		// Stop Run before restoring the shared config
		cancel()
		<-runDone
		cfg.Interval = prev
	})

	// The initial run publishes the endpoint
	require.Eventually(t, func() bool {
		return len(hc.GetDomainStatus("example.com").Endpoints) == 1
	}, 5*time.Second, 5*time.Millisecond)

	// A check that ran moments ago is reused, so a forced check returns right away without running another
	reqCtx, reqCancel := context.WithTimeout(ctx, 5*time.Second)
	defer reqCancel()
	err = hc.ForceCheck(reqCtx)
	require.NoError(t, err)
	assert.Equal(t, 1, mockProvider.CallCount)

	// After the minimum interval, a forced check runs for real: here it finds the endpoint down and which is recorded in the state
	time.Sleep(minForceInterval + 100*time.Millisecond)
	reqCtx2, reqCancel2 := context.WithTimeout(ctx, 5*time.Second)
	defer reqCancel2()
	mockChecker.Results = []checker.Result{{Endpoint: ep1, Healthy: false, Error: errors.New("down")}}
	before := hc.GetDomainStatus("example.com").LastUpdated
	err = hc.ForceCheck(reqCtx2)
	require.NoError(t, err)
	st := hc.GetDomainStatus("example.com")
	assert.True(t, st.LastUpdated.After(before), "a forced check updates the domain state")
	assert.Equal(t, 1, st.Endpoints[0].FailureCount)

	// A canceled context returns an error
	canceled, c2 := context.WithCancel(t.Context())
	c2()
	err = hc.ForceCheck(canceled)
	require.Error(t, err)
}

func TestNewHealthChecker(t *testing.T) {
	cfg := config.Get()
	prevDomains := cfg.Domains
	t.Cleanup(func() {
		cfg.Domains = prevDomains
	})

	cfg.Domains = []config.ConfigDomain{
		{
			RecordName:   "a.example.com",
			Provider:     "p1",
			TTL:          60,
			HealthChecks: config.ConfigHealthChecks{Attempts: 3, RecoverAfter: 2},
			Endpoints: []*config.ConfigEndpoint{
				{Name: "primary", URL: "http://192.0.2.1/health", IP: "192.0.2.1"},
				{Name: "backup", URL: "http://192.0.2.2/health", IP: "192.0.2.2", Priority: 1},
			},
		},
		{
			RecordName: "b.example.com",
			Provider:   "p2",
			TTL:        120,
			Endpoints: []*config.ConfigEndpoint{
				{Name: "only", URL: "http://192.0.2.3/health", IP: "192.0.2.3"},
			},
		},
	}

	t.Run("creates a checker for each domain", func(t *testing.T) {
		p1 := dns.NewMockProvider(false)
		p2 := dns.NewMockProvider(false)
		hc, err := NewHealthChecker(map[string]dns.Provider{"p1": p1, "p2": p2}, nil)
		require.NoError(t, err)
		require.Len(t, hc.domainCheckers, 2)
		assert.NotNil(t, hc.forceCh)

		a := hc.domainCheckers["a.example.com"]
		require.NotNil(t, a)
		assert.Same(t, p1, a.provider)
		assert.Equal(t, 60, a.ttl)
		assert.Equal(t, map[string]int{"192.0.2.1": 0, "192.0.2.2": 1}, a.priorities)
		assert.Equal(t, "a.example.com", a.checker.GetDomain())
		assert.Equal(t, 3, a.checker.GetMaxAttempts())
		assert.Equal(t, 2, a.checker.GetRecoverAfter())

		b := hc.domainCheckers["b.example.com"]
		require.NotNil(t, b)
		assert.Same(t, p2, b.provider)
		assert.Equal(t, 120, b.ttl)
		assert.Equal(t, checker.DefaultAttempts, b.checker.GetMaxAttempts())
		assert.Equal(t, 1, b.checker.GetRecoverAfter())

		// Nothing is reported before the first check
		assert.Empty(t, hc.GetDomainStatus("a.example.com").Endpoints)
	})

	t.Run("forced check before Run times out", func(t *testing.T) {
		hc, err := NewHealthChecker(map[string]dns.Provider{"p1": dns.NewMockProvider(false), "p2": dns.NewMockProvider(false)}, nil)
		require.NoError(t, err)

		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		err = hc.ForceCheck(ctx)
		require.ErrorIs(t, err, context.DeadlineExceeded)
	})

	t.Run("provider not configured", func(t *testing.T) {
		_, err := NewHealthChecker(map[string]dns.Provider{"p1": dns.NewMockProvider(false)}, nil)
		require.ErrorContains(t, err, "domain 'b.example.com' references DNS provider 'p2' that is not configured")
	})

	t.Run("nil provider", func(t *testing.T) {
		_, err := NewHealthChecker(map[string]dns.Provider{"p1": dns.NewMockProvider(false), "p2": nil}, nil)
		require.ErrorContains(t, err, "DNS provider 'p2' that is not configured")
	})
}

func TestHealthChecker_RunOnInterval(t *testing.T) {
	ep1 := &config.ConfigEndpoint{Name: "endpoint1", IP: "1.1.1.1"}
	mockChecker := &checker.MockChecker{
		Domain:      "example.com",
		MaxAttempts: 1,
		Results:     []checker.Result{{Endpoint: ep1, Healthy: false, Error: errors.New("down")}},
	}
	hc := &HealthChecker{
		forceCh: make(chan forceRequest, 1),
		domainCheckers: map[string]*domainChecker{
			"example.com": {checker: mockChecker, ttl: 60, failedIPs: make(map[string]int), provider: dns.NewMockProvider(false)},
		},
	}

	cfg := config.Get()
	prev := cfg.Interval
	cfg.Interval = 20 * time.Millisecond

	ctx, cancel := context.WithCancel(t.Context())
	runDone := make(chan error, 1)
	go func() {
		runDone <- hc.Run(ctx)
	}()
	t.Cleanup(func() {
		// Stop Run before restoring the shared config
		cancel()
		<-runDone //nolint:errcheck
		cfg.Interval = prev
	})

	// The endpoint fails every check, so its failure count is the number of checks that ran
	require.Eventually(t, func() bool {
		st := hc.GetDomainStatus("example.com")
		return len(st.Endpoints) == 1 && st.Endpoints[0].FailureCount >= 3
	}, 5*time.Second, 5*time.Millisecond)

	// Run returns without error once the context is canceled
	cancel()
	select {
	case err := <-runDone:
		require.NoError(t, err)
		// Put the result back for the cleanup function
		runDone <- nil
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after the context was canceled")
	}
}

func proxiedEndpointOptions() config.ConfigEndpointProviderOptions {
	return config.ConfigEndpointProviderOptions{
		Cloudflare: &config.ConfigEndpointCloudflareOptions{Proxied: true},
	}
}

func TestEndpointTarget(t *testing.T) {
	tests := []struct {
		name     string
		endpoint *config.ConfigEndpoint
		expected dns.Target
	}{
		{
			name:     "IPv4 is an A record",
			endpoint: &config.ConfigEndpoint{IP: "192.0.2.10"},
			expected: dns.Target{Type: "A", Value: "192.0.2.10"},
		},
		{
			name:     "IPv6 is an AAAA record",
			endpoint: &config.ConfigEndpoint{IP: "2001:db8::10"},
			expected: dns.Target{Type: "AAAA", Value: "2001:db8::10"},
		},
		{
			name:     "proxied IP",
			endpoint: &config.ConfigEndpoint{IP: "192.0.2.10", ProviderOptions: proxiedEndpointOptions()},
			expected: dns.Target{Type: "A", Value: "192.0.2.10", Proxied: true},
		},
		{
			name:     "cname is a CNAME record",
			endpoint: &config.ConfigEndpoint{CNAME: "tunnel.example.net"},
			expected: dns.Target{Type: "CNAME", Value: "tunnel.example.net"},
		},
		{
			name:     "proxied cname",
			endpoint: &config.ConfigEndpoint{CNAME: "tunnel.example.net", ProviderOptions: proxiedEndpointOptions()},
			expected: dns.Target{Type: "CNAME", Value: "tunnel.example.net", Proxied: true},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			target, err := endpointTarget(tc.endpoint)
			require.NoError(t, err)
			assert.Equal(t, tc.expected, target)
		})
	}

	t.Run("invalid IP", func(t *testing.T) {
		_, err := endpointTarget(&config.ConfigEndpoint{IP: "nope"})
		require.ErrorContains(t, err, `invalid IP address "nope"`)
	})
}

func TestTargetsMatch(t *testing.T) {
	a := dns.Target{Type: "A", Value: "192.0.2.10"}
	b := dns.Target{Type: "A", Value: "192.0.2.11"}

	assert.True(t, targetsMatch(nil, nil))
	assert.True(t, targetsMatch([]dns.Target{a, b}, []dns.Target{b, a}), "order does not matter")
	assert.False(t, targetsMatch([]dns.Target{a}, []dns.Target{a, b}))
	assert.False(t, targetsMatch([]dns.Target{a}, []dns.Target{b}))
	assert.False(t, targetsMatch([]dns.Target{a}, []dns.Target{{Type: "A", Value: "192.0.2.10", Proxied: true}}), "proxied is part of the target")
	assert.False(t, targetsMatch([]dns.Target{{Type: "CNAME", Value: "x.example.net"}}, []dns.Target{{Type: "A", Value: "x.example.net"}}), "type is part of the target")
}

// The user's setup: VPS endpoints published as plain A records, and a Cloudflare Tunnel as the last resort
func TestHealthChecker_CNAMETier(t *testing.T) {
	down := errors.New("down")

	endpoints := []*config.ConfigEndpoint{
		{Name: "vps-us", IP: "192.0.2.10"},
		{Name: "vps-eu", IP: "192.0.2.11"},
		{Name: "tunnel", CNAME: "0a1b2c3d.cfargotunnel.com", Priority: 1, ProviderOptions: proxiedEndpointOptions()},
	}
	vpsUS := dns.Target{Type: "A", Value: "192.0.2.10"}
	vpsEU := dns.Target{Type: "A", Value: "192.0.2.11"}
	tunnel := dns.Target{Type: "CNAME", Value: "0a1b2c3d.cfargotunnel.com", Proxied: true}

	provider := dns.NewMockProvider(false)
	mc := &checker.MockChecker{Domain: "example.com", MaxAttempts: 1}
	hc := &HealthChecker{
		domainCheckers: map[string]*domainChecker{
			"example.com": {
				checker:    mc,
				ttl:        60,
				priorities: endpointPriorities(endpoints),
				failedIPs:  make(map[string]int),
				provider:   provider,
			},
		},
	}
	setResults := func(healthy ...bool) {
		mc.Results = make([]checker.Result, len(endpoints))
		for i, ep := range endpoints {
			mc.Results[i] = checker.Result{Endpoint: ep, Healthy: healthy[i]}
			if !healthy[i] {
				mc.Results[i].Error = down
			}
		}
	}

	// The IP endpoints are published, and the tunnel is on standby
	setResults(true, true, true)
	hc.checkAndUpdateDNS(t.Context())
	assert.ElementsMatch(t, []dns.Target{vpsUS, vpsEU}, provider.LastTargets)
	assert.Equal(t, 1, provider.CallCount)

	// The tunnel failing while on standby changes nothing
	setResults(true, true, false)
	hc.checkAndUpdateDNS(t.Context())
	assert.Equal(t, 1, provider.CallCount)

	// One VPS down: the other one is published alone
	setResults(false, true, true)
	hc.checkAndUpdateDNS(t.Context())
	assert.Equal(t, []dns.Target{vpsEU}, provider.LastTargets)
	assert.Equal(t, 2, provider.CallCount)

	// All VPS down: fail over to the tunnel, a proxied CNAME
	setResults(false, false, true)
	hc.checkAndUpdateDNS(t.Context())
	assert.Equal(t, []dns.Target{tunnel}, provider.LastTargets)
	assert.Equal(t, 3, provider.CallCount)

	// Nothing changes while the situation is the same
	hc.checkAndUpdateDNS(t.Context())
	assert.Equal(t, 3, provider.CallCount)

	// The VPS come back: go back to the A records
	setResults(true, true, true)
	hc.checkAndUpdateDNS(t.Context())
	assert.ElementsMatch(t, []dns.Target{vpsUS, vpsEU}, provider.LastTargets)
	assert.Equal(t, 4, provider.CallCount)

	status := hc.GetDomainStatus("example.com")
	require.NotNil(t, status)
	assert.ElementsMatch(t, []DomainStatusEndpoint{
		{Healthy: true, Target: "192.0.2.10", Type: "A"},
		{Healthy: true, Target: "192.0.2.11", Type: "A"},
		{Healthy: true, Target: "0a1b2c3d.cfargotunnel.com", Type: "CNAME", Proxied: true},
	}, withoutTimes(status.Endpoints))
}

func TestHealthChecker_CNAMEFailoverWithRecoverAfter(t *testing.T) {
	endpoints := []*config.ConfigEndpoint{
		{Name: "vps", IP: "192.0.2.10"},
		{Name: "tunnel", CNAME: "tunnel.example.net", Priority: 1},
	}
	provider := dns.NewMockProvider(false)
	mc := &checker.MockChecker{Domain: "example.com", MaxAttempts: 1, RecoverAfter: 2}
	hc := &HealthChecker{
		domainCheckers: map[string]*domainChecker{
			"example.com": {
				checker:    mc,
				ttl:        60,
				priorities: endpointPriorities(endpoints),
				failedIPs:  make(map[string]int),
				provider:   provider,
			},
		},
	}
	setResults := func(vpsHealthy bool) {
		mc.Results = []checker.Result{
			{Endpoint: endpoints[0], Healthy: vpsHealthy},
			{Endpoint: endpoints[1], Healthy: true},
		}
	}

	setResults(true)
	hc.checkAndUpdateDNS(t.Context())
	assert.Equal(t, "192.0.2.10", provider.LastIPs[0])

	setResults(false)
	hc.checkAndUpdateDNS(t.Context())
	assert.Equal(t, []dns.Target{{Type: "CNAME", Value: "tunnel.example.net"}}, provider.LastTargets)

	// The VPS has to pass two checks before ddup goes back to it
	setResults(true)
	hc.checkAndUpdateDNS(t.Context())
	assert.Equal(t, 2, provider.CallCount)
	hc.checkAndUpdateDNS(t.Context())
	assert.Equal(t, 3, provider.CallCount)
	assert.Equal(t, []dns.Target{{Type: "A", Value: "192.0.2.10"}}, provider.LastTargets)
}

func TestHealthChecker_UpdateError_WithCNAME(t *testing.T) {
	endpoint := &config.ConfigEndpoint{Name: "tunnel", CNAME: "tunnel.example.net"}
	provider := dns.NewMockProvider(true)
	hc := &HealthChecker{
		domainCheckers: map[string]*domainChecker{
			"example.com": {
				checker:    &checker.MockChecker{Domain: "example.com", MaxAttempts: 1, Results: []checker.Result{{Endpoint: endpoint, Healthy: true}}},
				ttl:        60,
				priorities: endpointPriorities([]*config.ConfigEndpoint{endpoint}),
				failedIPs:  make(map[string]int),
				provider:   provider,
			},
		},
	}

	hc.checkAndUpdateDNS(t.Context())
	status := hc.GetDomainStatus("example.com")
	require.NotNil(t, status)
	assert.Equal(t, "Error updating DNS records: mock error", status.Error)
	assert.Equal(t, []dns.Target{{Type: "CNAME", Value: "tunnel.example.net"}}, provider.LastTargets)
}
