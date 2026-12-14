package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"sekailink/server/internal/client"
	"sekailink/server/internal/config"
)

// version se inyecta en release con -X main.version=<tag>
// (ver .github/workflows/release.yml). Es el modo diagnóstico del
// binario: --version imprime y sale, sin conectar a nada (issue #14).
var version = "dev"

func main() {
	log.SetFlags(log.Ltime | log.Lshortfile)

	showVersion := flag.Bool("version", false, "print version and exit")
	cfgPath := flag.String("config", "", "path to config file")
	relay := flag.String("relay", "ws://localhost:8080", "sekai-core WebSocket address")
	urlProvider := flag.String("url-provider", "", "URL provider (from web dashboard)")
	apiKey := flag.String("api-key", "", "API key (legacy, from web dashboard)")
	serverToken := flag.String("server-token", "", "server token (from enrollment; usually saved in config)")
	enroll := flag.String("enroll", "", "one-time enrollment token (15 min); exchanges for a durable server token and saves it")
	enrollOnly := flag.Bool("enroll-only", false, "with --enroll: exchange and save config, then exit (used by install.sh)")
	localHost := flag.String("local-host", "localhost", "local host to proxy to")
	localPort := flag.Int("local-port", 11434, "local port to proxy to")
	allowExternalHost := flag.Bool("allow-external-host", false, "allow proxying to non-loopback addresses")
	maxBodySize := flag.Int("max-body-size", config.DefaultMaxBodySizeMB, "max response body size in MB (1-100)")
	flag.Parse()

	if *showVersion {
		fmt.Printf("sekai-server %s\n", version)
		return
	}

	if *cfgPath == "" {
		defaultPath, err := config.DefaultConfigPath()
		if err != nil {
			log.Fatalf("cannot determine default config path: %v", err)
		}
		cfgPath = &defaultPath
	}

	cfg := &config.Config{
		Relay:             *relay,
		LocalHost:         *localHost,
		LocalPort:         *localPort,
		URLProvider:       *urlProvider,
		APIKey:            *apiKey,
		ServerToken:       *serverToken,
		AllowExternalHost: *allowExternalHost,
		MaxBodySizeMB:     *maxBodySize,
	}

	if existing, err := config.LoadFile(*cfgPath); err == nil {
		cfg = existing
	} else if !os.IsNotExist(err) {
		log.Printf("warning: cannot read config %s: %v", *cfgPath, err)
	}

	flag.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "relay":
			cfg.Relay = f.Value.String()
		case "url-provider":
			cfg.URLProvider = f.Value.String()
		case "api-key":
			cfg.APIKey = f.Value.String()
		case "server-token":
			cfg.ServerToken = f.Value.String()
		case "local-host":
			cfg.LocalHost = f.Value.String()
		case "local-port":
			if v, err := strconv.Atoi(f.Value.String()); err == nil {
				cfg.LocalPort = v
			}
		case "allow-external-host":
			cfg.AllowExternalHost = true
		case "max-body-size":
			if v, err := strconv.Atoi(f.Value.String()); err == nil {
				cfg.MaxBodySizeMB = v
			}
		}
	})

	enrollToken := *enroll

	// Env vars tienen prioridad sobre flag y config file
	if v := os.Getenv("RELAY"); v != "" {
		cfg.Relay = v
	}
	if v := os.Getenv("URL_PROVIDER"); v != "" {
		cfg.URLProvider = v
	}
	if v := os.Getenv("LOCAL_HOST"); v != "" {
		cfg.LocalHost = v
	}
	if v := os.Getenv("LOCAL_PORT"); v != "" {
		if p, err := strconv.Atoi(v); err == nil {
			cfg.LocalPort = p
		}
	}
	if v := os.Getenv("ALLOW_EXTERNAL_HOST"); v == "true" || v == "1" {
		cfg.AllowExternalHost = true
	}
	envKey := os.Getenv("SEKAILINK_API_KEY")
	keyFromEnv := envKey != ""
	if keyFromEnv {
		cfg.APIKey = envKey
	}
	envServerToken := os.Getenv("SEKAILINK_SERVER_TOKEN")
	serverTokenFromEnv := envServerToken != ""
	if serverTokenFromEnv {
		cfg.ServerToken = envServerToken
	}
	if v := os.Getenv("SEKAILINK_ENROLL"); v != "" {
		enrollToken = v
	}

	// Enrollment (issue #15): el token de un solo uso se canjea por
	// el server token durable acá, una sola vez, y se persiste en la
	// config (0600). El enrollment token nunca se guarda en disco.
	// Un segundo canje con el mismo token falla con error claro de
	// la web (already used / expired).
	if *enrollOnly && strings.TrimSpace(enrollToken) == "" {
		log.Fatalf("--enroll-only requires --enroll <token> (or SEKAILINK_ENROLL)")
	}
	if strings.TrimSpace(enrollToken) != "" {
		webBase := cfg.WebBase()
		log.Printf("enrolling with web %s...", webBase)
		res, err := client.Enroll(context.Background(), webBase, enrollToken)
		if err != nil {
			log.Fatalf("enrollment failed: %v", err)
		}
		cfg.ServerID = res.ServerID
		cfg.ServerToken = res.ServerToken
		cfg.APIKey = ""
		if res.URLProvider != "" {
			cfg.URLProvider = res.URLProvider
		} else if res.Code != "" {
			cfg.URLProvider = webBase + "/" + res.Code
		}
		if err := cfg.Save(*cfgPath); err != nil {
			log.Fatalf("cannot save enrolled config: %v", err)
		}
		log.Printf("enrolled server %s (code %s); server token saved to %s", res.ServerID, res.Code, *cfgPath)
		if *enrollOnly {
			return
		}
	}

	if err := cfg.Validate(); err != nil {
		log.Fatalf("invalid configuration: %v", err)
	}

	// No guardar secretos que vinieron por env en disco (el orquestador
	// ya los inyecta en cada arranque). El server token obtenido por
	// enrollment SÍ se persiste: es la credencial durable del agente.
	saveCfg := *cfg
	if keyFromEnv {
		saveCfg.APIKey = ""
	}
	if serverTokenFromEnv {
		saveCfg.ServerToken = ""
	}
	if err := saveCfg.Save(*cfgPath); err != nil {
		log.Printf("warning: cannot save config: %v", err)
	}

	log.Printf("url_provider: %s", cfg.URLProvider)
	log.Printf("relay (ws): %s", cfg.Relay)
	log.Printf("local: %s:%d", cfg.LocalHost, cfg.LocalPort)
	if cfg.ServerToken != "" {
		log.Printf("auth: server token (server_id %s)", cfg.ServerID)
	} else {
		log.Printf("auth: legacy api key (enroll with --enroll to get a server token)")
	}

	cl := client.New(cfg)

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		<-sig
		log.Println("received signal, shutting down...")
		cl.Stop()
	}()

	fmt.Println()
	log.Println("sekai-server started")
	if err := cl.Run(); err != nil {
		log.Fatalf("client error: %v", err)
	}
	log.Println("sekai-server stopped")
}
