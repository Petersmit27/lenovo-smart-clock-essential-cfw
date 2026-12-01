package main

import (
	"log"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// Cast is stopped with cast_cli, because stop cast_receiver leaves cast_shell
// and update_engine running; it also stops Cast's crash_uploader.
var (
	replacedServices = []string{"lenovo_alarm", "local_alarm", "lenovo_status", "panel_service", "input_service", "mute_service",
		"iot_audio", "audio_source", "external_control", "fdr_notify", "sntpd", "collectd"}
	keptServices = []string{"adbd", "wpa_supplicant", "dhcpcd", "net_mgr", "watchdog", "process_monitor", "sshd"}
)

// keepCastStopped stops Cast whenever it runs. At boot, init starts it
// about 20 s after boot, after cast_installer, so later than clockd.
func keepCastStopped() {
	for ; ; time.Sleep(10 * time.Second) {
		if out, err := exec.Command("/bin/pidof", "cast_shell").Output(); err != nil || len(out) == 0 {
			continue
		}
		if out, err := exec.Command("/system/chrome/cast_cli", "stop", "cast").CombinedOutput(); err != nil {
			log.Printf("services: cast_cli stop cast: %v %s", err, out)
		} else {
			log.Printf("services: stopped cast")
		}
		if err := statusLEDsOff(); err != nil {
			log.Printf("status LEDs: %v", err)
		}
	}
}

const statusLEDs = "/sys/devices/platform/soc/ff800000.aobus/ff805000.i2c/i2c-1/1-0054/sn3112_gva"

// statusLEDsOff switches the four status LEDs off, which panel_service's boot
// animation, or Cast, leave on when they are stopped. The driver takes the 12
// bytes in one write but reports 0 bytes written, which os.WriteFile treats as
// an error.
func statusLEDsOff() error {
	fd, err := syscall.Open(statusLEDs, syscall.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	_, err = syscall.Write(fd, make([]byte, 12))
	return err
}

func stopStockServices() {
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
