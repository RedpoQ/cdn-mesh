package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"cdnmesh/internal/build"
	"cdnmesh/internal/cfst"
	"cdnmesh/internal/profile"
	"cdnmesh/internal/routeragent"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "preflight":
		return preflightCmd(args[1:])
	case "router":
		if len(args) < 2 {
			return errors.New("usage: cdn-mesh router <run|scan|upload|check|cron|install-cfst>")
		}
		switch args[1] {
		case "run":
			return routerRunCmd(args[2:])
		case "install-cfst":
			return installCFSTCmd(args[2:])
		case "scan":
			return routerScanCmd(args[2:])
		case "upload":
			return routerUploadCmd(args[2:])
		case "check":
			return routerCheckCmd(args[2:])
		case "cron":
			return routerCronCmd(args[2:])
		default:
			return errors.New("unknown router command")
		}
	case "profile":
		return profileCmd(args[1:])
	case "version":
		fmt.Println("cdn-mesh " + build.Version)
		return nil
	default:
		return runOther(args)
	}
}

func preflightCmd(args []string) error {
	fs := flag.NewFlagSet("preflight", flag.ContinueOnError)
	configPath := fs.String("config", "", "router config JSON")
	jsonOut := fs.Bool("json", true, "JSON output")
	checkUpload := fs.Bool("check-upload", false, "send one deliberately invalid measurement to test the endpoint and token")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := routeragent.LoadConfig(*configPath)
	if err != nil {
		return err
	}
	result := routeragent.Preflight(cfg)
	if *checkUpload {
		result["upload_check"] = routeragent.CheckUpload(context.Background(), cfg)
	}
	if err := printJSON(result, *jsonOut); err != nil {
		return err
	}
	if probe, ok := result["upload_check"].(routeragent.UploadProbe); ok && !probe.OK {
		return fmt.Errorf("upload check failed: %s", probe.Message)
	}
	return nil
}

func installCFSTCmd(args []string) error {
	fs := flag.NewFlagSet("router install-cfst", flag.ContinueOnError)
	target := fs.String("target", "/usr/bin/cfst", "install path")
	arch := fs.String("arch", "", "architecture override, e.g. armv5/armv6/armv7")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := cfst.Install(context.Background(), *target, *arch); err != nil {
		return err
	}
	return printJSON(map[string]any{"installed": *target, "version": cfst.Version}, true)
}

func routerCheckCmd(args []string) error {
	fs := flag.NewFlagSet("router check", flag.ContinueOnError)
	configPath := fs.String("config", "", "router config JSON")
	dryRun := fs.Bool("dry-run", false, "print the plan and cost without sending any traffic")
	logPath := fs.String("log", "", "append a summary line to this log file")
	maxLogMiB := fs.Int("max-log-mib", 1, "rotate log at this size")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := routeragent.LoadConfig(*configPath)
	if err != nil {
		return err
	}
	if !cfg.Check.Enabled {
		return printJSON(map[string]any{"skipped": true, "reason": "check disabled in this profile"}, true)
	}
	plan, err := routeragent.PlanCheck(cfg)
	if err != nil {
		return err
	}
	if *dryRun {
		return printJSON(map[string]any{
			"profile": cfg.Profile, "plan": plan, "concurrency": plan.Concurrency,
			"estimated_kib": plan.EstimatedBytes / 1024, "writes_nothing": true,
		}, true)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(plan.TimeoutSeconds*plan.Probes/plan.Concurrency+10)*time.Second)
	defer cancel()
	samples := routeragent.CheckPath(ctx, cfg, plan)
	if len(samples) == 0 && plan.Probes > 0 {
		// Another job holds the link. Reporting zero probes as a result would look
		// like a measurement, so say plainly that this round was deferred.
		return printJSON(map[string]any{
			"skipped": true, "reason": "another agent job holds the link lock", "profile": cfg.Profile,
		}, true)
	}
	uploaded, uploadErr := routeragent.UploadPathSamples(ctx, cfg, samples)
	result := routeragent.Summary(samples)
	result["uploaded"] = uploaded
	result["profile"] = cfg.Profile
	if uploadErr != nil {
		// The probes already cost their bytes. Report what was collected before
		// failing, so a retry or an operator can see the samples instead of an
		// empty error and two hours of lost measurements.
		result["upload_error"] = uploadErr.Error()
	}
	if *logPath != "" {
		if err := routeragent.AppendLog(*logPath, int64(*maxLogMiB)*1024*1024, fmt.Sprintf("check %v", result)); err != nil {
			return err
		}
	}
	if err := printJSON(result, true); err != nil {
		return err
	}
	if uploadErr != nil {
		return fmt.Errorf("path samples measured but not uploaded: %w", uploadErr)
	}
	return nil
}

func routerCronCmd(args []string) error {
	fs := flag.NewFlagSet("router cron", flag.ContinueOnError)
	configPath := fs.String("config", "", "router config JSON")
	binary := fs.String("binary", "/usr/bin/cdn-mesh", "installed binary path")
	logPath := fs.String("log", "/var/log/cdn-mesh.log", "log file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := routeragent.LoadConfig(*configPath)
	if err != nil {
		return err
	}
	spec, err := profile.For(profile.Tier(cfg.Profile))
	if err != nil {
		return err
	}
	lines := spec.CronLines(*binary, *configPath, *logPath)
	fmt.Println("# profile:", spec.Summary())
	for _, line := range lines {
		fmt.Println(line)
	}
	return nil
}

func profileCmd(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: cdn-mesh profile <list|show|detect>")
	}
	switch args[0] {
	case "list":
		detected := profile.Detect()
		fmt.Printf("%-10s %-26s %-10s %-12s %s\n", "PROFILE", "ROUTER SCAN", "CHECK", "ROUTER MB/D", "CONTROLLER MB/D")
		for _, name := range profile.Names() {
			spec, err := profile.For(profile.Tier(name))
			if err != nil {
				return err
			}
			estimate := spec.Estimate()
			check := "off"
			if spec.Router.CheckEnabled {
				check = fmt.Sprintf("%dm", spec.Router.CheckIntervalMinutes)
			}
			marker := ""
			if profile.Tier(name) == detected {
				marker = "  <= detected"
			}
			fmt.Printf("%-10s %-26s %-10s %-12.0f %.0f%s\n", name,
				fmt.Sprintf("every %dh, %dx%ds", spec.Router.ScanIntervalHours, spec.Router.DownloadCount, spec.Router.DownloadSecs),
				check, estimate.ScanMiBPerDay, estimate.ControllerMiBPerDay, marker)
		}
		return nil
	case "show":
		name := ""
		if len(args) > 1 {
			name = args[1]
		}
		tier, err := profile.Resolve(name)
		if err != nil {
			return err
		}
		spec, err := profile.For(tier)
		if err != nil {
			return err
		}
		return printJSON(map[string]any{
			"profile": spec.Tier, "summary": spec.Summary(), "estimate": spec.Estimate(),
			"router": spec.Router, "canary": spec.Canary, "policy": spec.Policy,
		}, true)
	case "detect":
		tier := profile.Detect()
		spec, err := profile.For(tier)
		if err != nil {
			return err
		}
		return printJSON(map[string]any{"profile": tier, "summary": spec.Summary()}, true)
	default:
		return errors.New("usage: cdn-mesh profile <list|show|detect>")
	}
}

func routerRunCmd(args []string) error {
	fs := flag.NewFlagSet("router run", flag.ContinueOnError)
	configPath := fs.String("config", "", "router config JSON")
	logPath := fs.String("log", "/var/log/cdn-mesh.log", "log file")
	maxLogMiB := fs.Int("max-log-mib", 1, "rotate log at this size")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := routeragent.LoadConfig(*configPath)
	if err != nil {
		return err
	}
	return routeragent.Run(context.Background(), cfg, *logPath, int64(*maxLogMiB)*1024*1024)
}

func routerScanCmd(args []string) error {
	fs := flag.NewFlagSet("router scan", flag.ContinueOnError)
	configPath := fs.String("config", "", "router config JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := routeragent.LoadConfig(*configPath)
	if err != nil {
		return err
	}
	candidates, err := routeragent.Scan(context.Background(), cfg)
	if err != nil {
		return err
	}
	if err := routeragent.Upload(context.Background(), cfg, candidates); err != nil {
		return err
	}
	return printJSON(map[string]any{"uploaded": len(candidates), "result_file": cfg.ResultFile}, true)
}

func routerUploadCmd(args []string) error {
	fs := flag.NewFlagSet("router upload", flag.ContinueOnError)
	configPath := fs.String("config", "", "router config JSON")
	csvPath := fs.String("csv", "", "CFST CSV")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := routeragent.LoadConfig(*configPath)
	if err != nil {
		return err
	}
	candidates, err := routeragent.ParseCSV(*csvPath, cfg.TopN)
	if err != nil {
		return err
	}
	if err := routeragent.Upload(context.Background(), cfg, candidates); err != nil {
		return err
	}
	return printJSON(map[string]any{"uploaded": len(candidates)}, true)
}

func printJSON(value any, enabled bool) error {
	if !enabled {
		return nil
	}
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(data))
	return nil
}
