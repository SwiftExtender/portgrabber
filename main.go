// package main

// import (
// 	"bufio"
// 	"context"
// 	"fmt"
// 	"log"
// 	"net"
// 	"os"
// 	"strconv"
// 	"strings"
// 	"sync"
// 	"time"
// )

// // grabBanner connects to a TCP target and reads the initial response
// func grabBanner(target string, timeout time.Duration) string {
// 	ctx, cancel := context.WithTimeout(context.Background(), timeout)
// 	defer cancel()

// 	dialer := &net.Dialer{Timeout: timeout}
// 	conn, err := dialer.DialContext(ctx, "tcp", target)
// 	if err != nil {
// 		return fmt.Sprintf("[Failed: %v]", err)
// 	}
// 	defer conn.Close()

// 	// Set read deadline for banner retrieval
// 	conn.SetReadDeadline(time.Now().Add(timeout))
// 	buf := make([]byte, 1024)
// 	n, err := conn.Read(buf)

// 	if n > 0 {
// 		return strings.TrimSpace(string(buf[:n]))
// 	}
// 	return "[Open (No Banner)]"
// }

// func main() {
// 	filename := os.Args[1]
// 	concurrency, _ := strconv.Atoi(os.Args[2])
// 	timeoutArg, _ := strconv.Atoi(os.Args[3])
// 	timeout := time.Duration(timeoutArg) * time.Second

// 	// 📥 Determine input source (file arg or stdin)
// 	var scanner *bufio.Scanner
// 	if len(os.Args) > 1 {
// 		f, err := os.Open(filename)
// 		if err != nil {
// 			log.Fatalf("Failed to open file '%s': %v", filename, err)
// 		}
// 		defer f.Close()
// 		scanner = bufio.NewScanner(f)
// 	} else {
// 		scanner = bufio.NewScanner(os.Stdin)
// 	}

// 	var wg sync.WaitGroup
// 	sem := make(chan struct{}, concurrency)

// 	// 🔄 Process each line concurrently
// 	for scanner.Scan() {
// 		line := strings.TrimSpace(scanner.Text())
// 		if line == "" || strings.HasPrefix(line, "#") {
// 			continue
// 		}

// 		// Validate host:port format (supports IPv6: [::1]:8080)
// 		if _, _, err := net.SplitHostPort(line); err != nil {
// 			log.Printf("[Skip] Invalid format: %s", line)
// 			continue
// 		}

// 		wg.Add(1)
// 		sem <- struct{}{} // Acquire concurrency slot

// 		go func(target string) {
// 			defer wg.Done()
// 			defer func() { <-sem }() // Release concurrency slot

// 			banner := grabBanner(target, timeout)
// 			fmt.Printf("%s -> %s\n", target, banner)
// 		}(line)
// 	}

// 	if err := scanner.Err(); err != nil {
// 		log.Fatalf("Read error: %v", err)
// 	}

//		wg.Wait() // Wait for all goroutines to finish
//	}
package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

func firstCheck(target string, ctx context.Context, timeout time.Duration, verbose bool) (string, bool) {
	dialer := &net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", target)
	if err != nil {
		if (verbose) {
			fmt.Sprintf("[Failed: %v]", err)
		}
		
	}
	defer conn.Close()
	conn.Write([]byte("GET / HTTP/1.0\r\n\r\n"))
	conn.SetReadDeadline(time.Now().Add(timeout))
	buf := make([]byte, 2048)
	n, err := conn.Read(buf)
	if n > 0 {
		return strings.TrimSpace(string(buf[:n])), true
	}

	// Handle cases where connection opens but sends no data
	if err != nil {
		if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
			return "[Open (Timeout)]", false
		}
		return "[Open (Read Error)]", false
	}
	return "[Open (No Banner)]", true
}

func secondCheck(target string, ctx context.Context, timeout time.Duration, verbose bool) (string, bool) {
	host, portStr, err := net.SplitHostPort(target)
	if err != nil {
		return "[Invalid target: %v]", false
	}
	port, _ := strconv.Atoi(portStr)

	// Detect if this is likely HTTPS
	isHTTPS := (port == 443 || port == 8443 || port == 4443)

	var conn net.Conn

	if isHTTPS {
		// 🔐 HTTPS: Use TLS handshake
		tlsConfig := &tls.Config{
			InsecureSkipVerify: true, // ⚠️ For scanning only; disables cert validation
			ServerName:         host,  // Required for SNI (virtual hosting)
		}
		dialer := &net.Dialer{Timeout: timeout}
		conn, err = tls.DialWithDialer(dialer, "tcp", target, tlsConfig)
	} else {
		// 🔓 HTTP: Plain TCP connection
		dialer := &net.Dialer{Timeout: timeout}
		conn, err = dialer.DialContext(ctx, "tcp", target)
	}

	if err != nil {
		return "[Failed: %v]", false
	}
	defer conn.Close()

	// ✅ Build proper HTTP/1.1 GET request (works for both HTTP and HTTPS)
	// HTTP/1.0 is simpler but Host header is still good practice
	request := fmt.Sprintf(
		"GET / HTTP/1.1\r\n"+
			"Host: %s\r\n"+
			"Connection: close\r\n"+
			"User-Agent: BannerGrab/1.0\r\n"+
			"\r\n",
		host,
	)

	// Send request with write deadline
	conn.SetWriteDeadline(time.Now().Add(timeout))
	_, err = conn.Write([]byte(request))
	if err != nil {
		return "[Write Error: %v]", false
	}

	// Read response with read deadline
	conn.SetReadDeadline(time.Now().Add(timeout))
	buf := make([]byte, 4096) // Larger buffer for full headers
	n, err := conn.Read(buf)

	if n > 0 {
		response := string(buf[:n])
		// Extract just the status line + key headers for concise output
		lines := strings.SplitN(response, "\r\n", 10)
		if len(lines) > 0 {
			status := strings.TrimSpace(lines[0]) // e.g., "HTTP/1.1 200 OK"
			// Look for Server or X-Powered-By header
			for _, line := range lines[1:] {
				lower := strings.ToLower(line)
				if strings.HasPrefix(lower, "server:") || strings.HasPrefix(lower, "x-powered-by:") {
					return fmt.Sprintf("%s | %s", status, strings.TrimSpace(line)),true
				}
			}
			return status, true // Fallback: just return status line
		}
		// If parsing fails, return first 200 chars
		return strings.TrimSpace(response[:min(n, 200)]),true
	}

	// Handle read errors
	if err != nil {
		if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
			return "[Timeout]", false
		}
		return "[Read Error: %v]", false
	}
	return "[Connected (No Response)]", false
}

// grabBanner connects to a TCP target and reads the initial response
func grabBanner(target string, timeout time.Duration, verbose bool) string {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	res1, _ := firstCheck(target, ctx, timeout, verbose)
	
	res2, _ := secondCheck(target, ctx, timeout, verbose)

	fullresult := ""
	if res1 != "" {
		fullresult += "check1###:" + res1
	}
	if res2 != "" {
		fullresult += "check2###:" + res2
	}
	return fullresult

	
}

func main() {
	filename := flag.String("f","","file with input or (-) stdin")
	concurrency := flag.Int("c", 100, "Number of concurrent connections") 	
	timeoutArg := flag.Int("t", 3, "timeout")
	timeout := time.Duration(*timeoutArg) * time.Second
	verbose := flag.Bool("v",false,"verbose run")
	flag.Parse()
	// 📥 Determine input source: file argument, explicit "-", or stdin
	var scanner *bufio.Scanner
	fmt.Println(*filename)
	switch {
	case len(os.Args) > 1 && *filename != "-":
		f, err := os.Open(*filename)
		if err != nil {
			log.Fatalf("Failed to open file '%s': %v", *filename, err)
		}
		defer f.Close()
		scanner = bufio.NewScanner(f)
		if (*verbose) {
			log.Printf("Reading targets from file: %s", *filename)
		}
	default:
		scanner = bufio.NewScanner(os.Stdin)
		if (*verbose) {
			log.Println("Waiting for input via stdin (pipe or manual entry)...")
		}
		
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	sem := make(chan struct{}, *concurrency)
	results := make(map[string]string)
	// 🔄 Process each line concurrently
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		// Validate host:port format (supports IPv4, IPv6, hostnames)
		if _, _, err := net.SplitHostPort(line); err != nil {
			if (*verbose) {
				log.Printf("[Skip] Invalid format: %s", line)
			}
			continue
		}

		wg.Add(1)
		sem <- struct{}{} // Acquire concurrency slot

		go func(target string) {
			defer wg.Done()
			defer func() { <-sem }() // Release concurrency slot

			banner := grabBanner(target, timeout, *verbose)
			mu.Lock()
			results[target] = banner
			mu.Unlock()
		}(line)
	}

	if err := scanner.Err(); err != nil {
		if (*verbose) {
			log.Fatalf("Read error: %v", err)
		}
		os.Exit(1)
	}

	wg.Wait() 
	keys := make([]string, 0, len(results))
	for k := range results {
		keys = append(keys, k)
	}
	sort.Strings(keys) // Deterministic output

	var jsonArray []map[string]string
	for _, k := range keys {
		jsonArray = append(jsonArray, map[string]string{k: results[k]})
	}

	jsonOutput, err := json.MarshalIndent(jsonArray, "", "  ")
	if err != nil {
		{
			log.Fatalf("❌ JSON marshal error: %v", err)
		}
		os.Exit(1)
	}
	fmt.Println(keys)
	fmt.Println(string(jsonOutput))
}