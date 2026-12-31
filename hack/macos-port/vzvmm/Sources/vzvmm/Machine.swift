import Foundation
import Virtualization

struct VMError: LocalizedError {
    let message: String
    init(_ message: String) { self.message = message }
    var errorDescription: String? { message }
}

/// A virtio-fs directory share. hcsshim uses the tags hcs-ro and hcs-rw for
/// the disk scheme (internal/vzdisk) and hcs-shares for bind mounts.
struct Share {
    let tag: String
    let path: String
    let readOnly: Bool
}

/// What a utility VM is created with. It mirrors the parts of OpenVMM's
/// VMConfig that a VZ guest uses (D-M9).
struct VMSpec {
    var kernel = ""
    var initrd = ""
    var cmdline = ""
    var cpus = 2
    var memoryMiB: UInt64 = 1024
    var shares: [Share] = []
    /// Hybrid-vsock prefix: a guest connection to host port P is relayed to
    /// the Unix socket <prefix>_<service GUID of P>, as OpenVMM does with
    /// HVSocketConfig.path.
    var hvsocketPrefix = ""
    /// Guest-to-host vsock ports to relay. VZ has no wildcard listener, so
    /// every port must be declared.
    var vsockPorts: [UInt32] = []
    /// File for the guest console (hvc0); none if empty.
    var consolePath = ""
    /// Attach a NAT network device with this MAC (xx:xx:xx:xx:xx:xx); none if empty.
    var natMAC = ""
}

/// The default guest-to-host ports for an LCOW guest: entropy (1), the GCS
/// log (109), the bring-up stages and kernel log (2056, 2058), the GCS bridge
/// (0x40000000) and the stdio ports the host allocates after it.
func defaultLCOWPorts(stdioPorts: UInt32 = 1024) -> [UInt32] {
    var ports: [UInt32] = [1, 109, 2056, 2058]
    for p in 0..<(stdioPorts + 1) { ports.append(0x4000_0000 + p) }
    return ports
}

private final class Delegate: NSObject, VZVirtualMachineDelegate {
    let onStop: (Error?) -> Void
    init(onStop: @escaping (Error?) -> Void) { self.onStop = onStop }
    func guestDidStop(_ virtualMachine: VZVirtualMachine) { onStop(nil) }
    func virtualMachine(_ virtualMachine: VZVirtualMachine, didStopWithError error: Error) { onStop(error) }
}

/// A Virtualization.framework VM. All VZ calls run on its queue.
final class Machine {
    let spec: VMSpec
    private let queue = DispatchQueue(label: "vzvmm.vm")
    private let vm: VZVirtualMachine
    private var delegate: Delegate!
    private var relay: VsockRelay?
    private var console: FileHandle?

    private let lock = NSLock()
    private var stopped = false
    private var stopError: Error?
    private let stoppedSem = DispatchSemaphore(value: 0)

    init(spec: VMSpec) throws {
        self.spec = spec
        let c = VZVirtualMachineConfiguration()
        c.platform = VZGenericPlatformConfiguration()
        c.cpuCount = spec.cpus
        c.memorySize = spec.memoryMiB * 1_048_576

        let boot = VZLinuxBootLoader(kernelURL: URL(fileURLWithPath: spec.kernel))
        if !spec.initrd.isEmpty { boot.initialRamdiskURL = URL(fileURLWithPath: spec.initrd) }
        boot.commandLine = spec.cmdline
        c.bootLoader = boot

        c.entropyDevices = [VZVirtioEntropyDeviceConfiguration()]
        c.socketDevices = [VZVirtioSocketDeviceConfiguration()]
        c.directorySharingDevices = try spec.shares.map { s in
            try VZVirtioFileSystemDeviceConfiguration.validateTag(s.tag)
            let fs = VZVirtioFileSystemDeviceConfiguration(tag: s.tag)
            fs.share = VZSingleDirectoryShare(directory: VZSharedDirectory(url: URL(fileURLWithPath: s.path), readOnly: s.readOnly))
            return fs
        }
        if !spec.natMAC.isEmpty {
            guard let mac = VZMACAddress(string: spec.natMAC) else { throw VMError("bad MAC address \(spec.natMAC)") }
            let net = VZVirtioNetworkDeviceConfiguration()
            net.macAddress = mac
            net.attachment = VZNATNetworkDeviceAttachment()
            c.networkDevices = [net]
        }
        if !spec.consolePath.isEmpty {
            FileManager.default.createFile(atPath: spec.consolePath, contents: nil)
            guard let fh = FileHandle(forWritingAtPath: spec.consolePath) else {
                throw VMError("open console file \(spec.consolePath)")
            }
            console = fh
            let port = VZVirtioConsoleDeviceSerialPortConfiguration()
            port.attachment = VZFileHandleSerialPortAttachment(fileHandleForReading: nil, fileHandleForWriting: fh)
            c.serialPorts = [port]
        }
        do {
            try c.validate()
        } catch {
            throw VMError("Virtualization.framework rejected the configuration: \(error.localizedDescription)")
        }
        vm = VZVirtualMachine(configuration: c, queue: queue)
        delegate = Delegate { [weak self] err in self?.markStopped(err) }
        queue.sync { vm.delegate = delegate }
    }

    private func markStopped(_ err: Error?) {
        lock.lock()
        if stopped { lock.unlock(); return }
        stopped = true
        stopError = err
        lock.unlock()
        relay?.stop()
        stoppedSem.signal()
    }

    /// Starts the VM and its vsock relay.
    func start() throws {
        let done = DispatchSemaphore(value: 0)
        var result: Result<Void, Error> = .success(())
        queue.async { [self] in
            if !spec.hvsocketPrefix.isEmpty, let dev = vm.socketDevices.first as? VZVirtioSocketDevice {
                let r = VsockRelay(prefix: spec.hvsocketPrefix)
                for p in spec.vsockPorts { dev.setSocketListener(r.listener, forPort: p) }
                relay = r
            }
            vm.start { r in result = r; done.signal() }
        }
        done.wait()
        if case .failure(let e) = result { throw VMError("start VM: \(e.localizedDescription)") }
    }

    /// Waits for the VM to stop, up to timeout (forever if nil). Returns
    /// false on timeout.
    func wait(timeout: DispatchTime? = nil) -> Bool {
        if stoppedSem.wait(timeout: timeout ?? .distantFuture) == .timedOut { return false }
        stoppedSem.signal()
        return true
    }

    var isStopped: Bool { lock.lock(); defer { lock.unlock() }; return stopped }
    var exitError: Error? { lock.lock(); defer { lock.unlock() }; return stopError }

    /// Powers the VM off (TeardownVM).
    func stop() {
        if isStopped { return }
        let done = DispatchSemaphore(value: 0)
        queue.async { [self] in
            if vm.canStop {
                vm.stop { _ in done.signal() }
            } else {
                done.signal()
            }
        }
        done.wait()
        markStopped(nil)
    }

    func pause() throws {
        try run { vm, cb in vm.pause(completionHandler: cb) }
    }

    func resume() throws {
        try run { vm, cb in vm.resume(completionHandler: cb) }
    }

    private func run(_ op: @escaping (VZVirtualMachine, @escaping (Result<Void, Error>) -> Void) -> Void) throws {
        let done = DispatchSemaphore(value: 0)
        var result: Result<Void, Error> = .success(())
        queue.async { [self] in op(vm) { r in result = r; done.signal() } }
        done.wait()
        if case .failure(let e) = result { throw e }
    }
}
