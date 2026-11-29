# Kernel

The stock kernel is Linux 4.9.113 from Amlogic's vendor tree, not mainline: its configuration has 155 `CONFIG_AMLOGIC_*` options and `CONFIG_ARCH_MESON` is off. It was built on 2022-06-29 with Linaro GCC 6.3-2017.02. The full configuration is available on the clock as `/proc/config.gz`.

This page collects what is known about replacing or extending it. None of it is needed for the planned Home Assistant daemon, which only uses existing kernel interfaces.

## Secure boot

The boot partitions (`boot_a`, `boot_b`) hold an Android boot image (`ANDROID!` header, 2048-byte pages):

| Part | Size | Load address |
|------|------|--------------|
| kernel | 8853504 bytes | `0x1080000` |
| ramdisk | 4341760 bytes | `0x1000000` |
| second | 49152 bytes | |
| after the image | 512 bytes | |

The kernel, the ramdisk and the second part have no recognisable header (no arm64 `Image` magic, no gzip header) and an entropy of 8.0 bits per byte, so they are encrypted (?). The 512 bytes after the image fit an RSA-4096 signature (?).

This matches earlier research on this clock: [haxx.in](https://haxx.in/posts/dumping-the-amlogic-a113x-bootrom/) and [boredpentester](https://boredpentester.com/retreading-the-amlogic-a113x-trustzone-exploit-process/) report that Amlogic secure boot is enabled (BL31 prints `AXG secure boot`) and that the bootloaders are AES-encrypted and RSA-signed with keys held in eFuses.

Consequences:

- A self-built kernel cannot simply be flashed: without the signing keys, U-Boot would most likely refuse it (?). This was not tried. A safe test would load an image into RAM through USB burn mode and boot it from there, without writing to flash.
- The ramdisk is part of the same encrypted image, so `/init.rc` and everything else in the ramdisk cannot be changed either. See [stock-firmware.md](stock-firmware.md#boot-hooks) for the hooks on `/system` that can be used instead.

## Ways to run kernel code

### Kernel modules

This is the most practical option.

- `CONFIG_MODULES=y` and `CONFIG_MODULE_SIG` is not set, so modules are not signed. `CONFIG_MODVERSIONS` is not set either, so the kernel only compares the version string (`vermagic`).
- The stock modules (`/lib/kernel/modules/`: `dhd_sdio.ko`, `snd-aloop.ko`, `optee.ko`, `optee_armtz.ko`) have `vermagic=4.9.y SMP preempt mod_unload aarch64`. A self-built module needs exactly this string.
- Building one needs a matching kernel tree and compiler. Lenovo's open-source archive for build `1.46.0.0.2` (see the [README](../README.md#firmware-version)) has both: the kernel source (4.9.113, the same version), `build_kernel.sh` with the `meson64_smarthome_defconfig` configuration, and the Linaro GCC 6.3.1 toolchain that also built the running kernel. The archive is from 2020 and the running kernel from 2022, so the tree should be configured with the clock's own `/proc/config.gz` rather than the defconfig. This has not been tried yet.

The archive also contains the device-tree sources for Amlogic's S420 reference board, which this clock is built on (`axg_s420_v03gva.dts` is the one `build_kernel.sh` builds).

### Physical memory

`CONFIG_DEVMEM=y`, and `/dev/mem` gives root access to physical memory and device registers; `mute_service` already uses it. Register access from userspace covers many hardware needs without any kernel code.

### kexec

`CONFIG_KEXEC` is not set; `sys_kexec_load` is only a stub. With a kexec implementation loaded as a module, the running stock kernel could start a self-built kernel from RAM, which would get around secure boot because the bootloader is not involved (?). Such modules exist for other Android kernels, but none has been tried here, and it would be substantial work.

### Mainline Linux

The A113X is supported in mainline Linux as `meson-axg`, with a device tree for Amlogic's S400 reference board (?). Most of the clock's hardware has mainline drivers: UART, I2C, PWM, GPIO, the AXG audio blocks (TDM and PDM), SDIO with `brcmfmac` for the AP6256, and the `stk3310` light sensor (not checked against this board). The TM1652 display, the SN3112 LED driver and the mir3da accelerometer would stay in userspace, as they are now.

A mainline kernel could only be started through kexec, or by getting past secure boot.

### Bootloader exploits

The earlier research found a decryption oracle in USB recovery mode and an array overflow in BL31 that gives code execution at EL3. In principle this could be used to disable signature checks, but that research stayed largely in emulation, and nothing here builds on it.
