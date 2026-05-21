package balancer

import (
	"context"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

type ServerState int

const (
	StateHealthy ServerState = iota
	StateSuspect
	StateUnhealthy
)

func (s ServerState) String() string {
	switch s {
	case StateHealthy:
		return "HEALTHY"
	case StateSuspect:
		return "SUSPECT"
	case StateUnhealthy:
		return "UNHEALTHY"
	default:
		return "UNKNOWN"
	}
}

const (
	FailureThreshold = 3
	SuccessThreshold = 2
)

type backendState struct {
	state                ServerState
	consecutiveFailures  int32
	consecutiveSuccesses int32
}

type LoadBalancer struct {
	servers      []string
	currentIndex int
	mu           sync.Mutex

	backends map[string]*backendState
	stateMu  sync.RWMutex
	wg       sync.WaitGroup
}

func NewLoadBalancer(servers []string) *LoadBalancer {

	backends := make(map[string]*backendState)

	for _, server := range servers {
		backends[server] = &backendState{state: StateHealthy}
	}

	return &LoadBalancer{
		servers:      servers,
		currentIndex: 0,
		backends:     backends,
	}
}

func (lb *LoadBalancer) transition(server string, newState ServerState) {
	lb.stateMu.Lock()
	defer lb.stateMu.Unlock()

	bs := lb.backends[server]
	oldState := bs.state

	if !isValidTransition(oldState, newState) {
		return //illegal transition -- ignore
	}

	if oldState == newState {
		return
	}

	bs.state = newState

	if newState == StateUnhealthy {
		atomic.StoreInt32(&bs.consecutiveSuccesses, 0)
	}

	if newState == StateSuspect {
		atomic.StoreInt32(&bs.consecutiveFailures, 0)
	}

	if newState == StateHealthy {
		atomic.StoreInt32(&bs.consecutiveFailures, 0)
		atomic.StoreInt32(&bs.consecutiveSuccesses, 0)
	}

	fmt.Printf("Server %s: %s -> %s\n", server, oldState, newState)
}

func isValidTransition(from, to ServerState) bool {
	switch from {
	case StateHealthy:
		return to == StateSuspect || to == StateUnhealthy
	case StateSuspect:
		return to == StateHealthy || to == StateUnhealthy
	case StateUnhealthy:
		return to == StateHealthy
	}
	return false
}

func (lb *LoadBalancer) recordFailure(server string) {
	bs := lb.backends[server]
	newCount := atomic.AddInt32(&bs.consecutiveFailures, 1)

	if newCount == FailureThreshold {
		lb.transition(server, StateSuspect)
	}
}

func (lb *LoadBalancer) recordSuccess(server string) {
	bs := lb.backends[server]
	atomic.StoreInt32(&bs.consecutiveFailures, 0)
}

func (lb *LoadBalancer) getState(server string) ServerState {
	lb.stateMu.RLock()
	defer lb.stateMu.RUnlock()
	return lb.backends[server].state
}

func (lb *LoadBalancer) handleProbeFailure(server string) {
	bs := lb.backends[server]

	// Reset recovery streak on any probe failure
	atomic.StoreInt32(&bs.consecutiveSuccesses, 0)

	// Transition to UNHEALTHY
	lb.transition(server, StateUnhealthy)
}

func (lb *LoadBalancer) handleProbeSuccess(server string) {
	bs := lb.backends[server]
	currentState := lb.getState(server)

	switch currentState {
	case StateHealthy:
		return
	case StateSuspect:
		// 1 Successful probe is enough to clear suspicion
		lb.transition(server, StateHealthy)
	case StateUnhealthy:
		// Need M=2 consecutive success for recovery
		newCount := atomic.AddInt32(&bs.consecutiveSuccesses, 1)
		if newCount == SuccessThreshold {
			lb.transition(server, StateHealthy)
		}
	}
}

func (lb *LoadBalancer) isHealthy(server string) bool {
	lb.stateMu.RLock()
	defer lb.stateMu.RUnlock()
	return lb.backends[server].state == StateHealthy
}

func (lb *LoadBalancer) checkHealth(server string) {
	//try to connect with the server
	conn, err := net.DialTimeout("tcp", server, 2*time.Second)

	if err != nil {
		fmt.Printf("Active probe failed for %s: %v\n", server, err)
		lb.handleProbeFailure(server)
		return
	}

	conn.Close()
	lb.handleProbeSuccess(server)
}

func (lb *LoadBalancer) startHealthChecker(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	fmt.Println("Health checker started (checking every second)")

	for {
		select {
		case <-ctx.Done():
			fmt.Println("Health checker stopping, Context cancelled")
			return
		case <-ticker.C:
			fmt.Println("Running health checks...")
			for _, server := range lb.servers {
				lb.checkHealth(server)
			}
		}
	}
}

func (lb *LoadBalancer) getNextServer() string {
	lb.mu.Lock()
	defer lb.mu.Unlock()

	// startIndex := lb.currentIndex
	attempts := 0

	for attempts < len(lb.servers) {
		server := lb.servers[lb.currentIndex]
		lb.currentIndex = (lb.currentIndex + 1) % len(lb.servers)

		if lb.isHealthy(server) {
			return server
		}

		attempts++
	}

	return ""
}

func (lb *LoadBalancer) Start(ctx context.Context, address string) error {
	listener, err := net.Listen("tcp", address)

	if err != nil {
		return err
	}

	defer listener.Close()

	fmt.Printf("Load Balancer Listening on %s\n", address)
	fmt.Printf("Forwarding to backends: %v\n", lb.servers)

	//start health checker in background
	go lb.startHealthChecker(ctx)

	//Listener closer goroutine -- closes listener when context is cancelled
	go func() {
		<-ctx.Done()
		fmt.Println("Shutdown signal received, closing listener...")
		listener.Close()
	}()

	for {
		conn, err := listener.Accept()

		if err != nil {
			// Differentiate we asked to shutdown from real errors
			if ctx.Err() != nil {
				fmt.Println("Context cancelled, shutting down, No longer accepting connections")
				break
			}

			fmt.Println("Error accepting connection:", err)
			continue
		}

		lb.wg.Add(1)
		go func() {
			defer lb.wg.Done()
			handleConnection(conn, lb)
		}()
	}

	fmt.Println("Draining in-flight connections...")
	done := make(chan struct{})
	go func() {
		lb.wg.Wait()
		close(done)
	}()

	select {
	case <-time.After(30 * time.Second):
		fmt.Println("Drain timeout: forcing exit with in-flight connections")
		break
	case <-done:
		fmt.Println("All connections drained, shutting down...")
	}

	return nil
}
