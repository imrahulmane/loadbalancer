package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/imrahulmane/loadbalancer/balancer"
)

func main() {
	servers := []string{
		"localhost:9001",
		"localhost:9002",
		"localhost:9003",
	}

	lb := balancer.NewLoadBalancer(servers)

	// Root Context
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	//signal handler
	go func() {
		sigChan := make(chan os.Signal, 1)
		signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
		sig := <-sigChan
		fmt.Printf("\nShutdown signal received: %v\n", sig)
		cancel()
	}()

	fmt.Println("Starting New Loadbalancer...")
	err := lb.Start(ctx, ":8090")

	if err != nil {
		fmt.Println("Error starting load balancer:", err)
	}

}
