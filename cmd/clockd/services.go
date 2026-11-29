package main

import (
	"log"
	"os/exec"
	"strings"
)

// Cast is stopped with cast_cli, because stop cast_receiver leaves cast_shell
// and update_engine running; it also stops Cast's crash_uploader.
var (
	replacedServices = []string{"lenovo_alarm", "local_alarm", "lenovo_status", "panel_service", "input_service", "mute_service",
		"iot_audio", "audio_source", "external_control", "fdr_notify", "sntpd", "collectd"}
	keptServices = []string{"adbd", "wpa_supplicant", "dhcpcd", "net_mgr", "watchdog", "process_monitor", "sshd"}
)

func stopStockServices() {
	if out, err := exec.Command("/bin/pidof", "cast_shell").Output(); err != nil || len(out) == 0 {
		log.Printf("services: cast is not running")
	} else if out, err := exec.Command("/system/chrome/cast_cli", "stop", "cast").CombinedOutput(); err != nil {
		log.Printf("services: cast_cli stop cast: %v %s", err, out)
	} else {
		log.Printf("services: stopped cast")
	}
	for _, name := range replacedServices {
		before := serviceState(name)
		if before != "running" {
			log.Printf("services: %s already %s", name, before)
			continue
		}
		if out, err := exec.Command("/bin/stop", name).CombinedOutput(); err != nil {
			log.Printf("services: stop %s: %v %s", name, err, out)
		} else {
			log.Printf("services: stopped %s", name)
		}
	}
	var running []string
	for _, name := range keptServices {
		if state := serviceState(name); state != "running" {
			log.Printf("services: %s is %q, expected running", name, state)
		} else {
			running = append(running, name)
		}
	}
	log.Printf("services: kept %s", strings.Join(running, " "))
}

func serviceState(name string) string {
	out, _ := exec.Command("/bin/getprop", "init.svc."+name).Output()
	return strings.TrimSpace(string(out))
}
