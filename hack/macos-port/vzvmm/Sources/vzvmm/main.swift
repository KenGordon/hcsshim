import Darwin
import Foundation

// vzvmm runs one Linux utility VM with Virtualization.framework for hcsshim
// on macOS, as OpenVMM does on Linux (D-M1).
//
//   vzvmm boot [options]   boot a VM from the command line and run it until
//                          it stops, the timeout passes or a signal arrives.

let usage = """
usage: vzvmm boot --kernel PATH [--initrd PATH] [--cmdline STR] [--cpus N] [--memory-mib N]
                  [--share TAG=DIR[:ro]]... [--hvsocket-prefix PATH] [--vsock-ports LIST]
                  [--console FILE] [--nat-mac MAC] [--timeout SECONDS]

  --hvsocket-prefix  relay guest connections to host vsock port P to the Unix socket
                     PATH_<service GUID of P>, as OpenVMM's --vmbus-vsock-path does
  --vsock-ports      ports to relay: comma-separated numbers or ranges (lo-hi, hex with 0x);
                     default 1,109,2056,2058,0x40000000-0x40000400
"""

func fail(_ msg: String) -> Never {
    FileHandle.standardError.write(("vzvmm: " + msg + "\n").data(using: .utf8)!)
    exit(2)
}

func parsePort(_ s: String) -> UInt32? {
    s.hasPrefix("0x") ? UInt32(s.dropFirst(2), radix: 16) : UInt32(s)
}

func parsePorts(_ s: String) -> [UInt32] {
    var ports: [UInt32] = []
    for part in s.split(separator: ",") {
        let r = part.split(separator: "-", maxSplits: 1).map(String.init)
        guard let lo = parsePort(r[0]), let hi = r.count == 2 ? parsePort(r[1]) : lo, lo <= hi else {
            fail("bad port list \(s)")
        }
        ports.append(contentsOf: lo...hi)
    }
    return ports
}

func bootMain(_ args: [String]) -> Int32 {
    var spec = VMSpec()
    spec.vsockPorts = defaultLCOWPorts()
    var timeout: Double = 0
    var i = 0
    func value() -> String {
        i += 1
        guard i < args.count else { fail("\(args[i - 1]) needs a value") }
        return args[i]
    }
    while i < args.count {
        switch args[i] {
        case "--kernel": spec.kernel = value()
        case "--initrd": spec.initrd = value()
        case "--cmdline": spec.cmdline = value()
        case "--cpus": spec.cpus = Int(value()) ?? 0
        case "--memory-mib": spec.memoryMiB = UInt64(value()) ?? 0
        case "--share":
            let v = value()
            guard let eq = v.firstIndex(of: "=") else { fail("bad --share \(v)") }
            var dir = String(v[v.index(after: eq)...])
            let ro = dir.hasSuffix(":ro")
            if ro { dir.removeLast(3) }
            spec.shares.append(Share(tag: String(v[..<eq]), path: dir, readOnly: ro))
        case "--hvsocket-prefix": spec.hvsocketPrefix = value()
        case "--vsock-ports": spec.vsockPorts = parsePorts(value())
        case "--console": spec.consolePath = value()
        case "--nat-mac": spec.natMAC = value()
        case "--timeout": timeout = Double(value()) ?? 0
        case "-h", "--help": print(usage); return 0
        default: fail("unknown option \(args[i])\n\(usage)")
        }
        i += 1
    }
    if spec.kernel.isEmpty || spec.cpus < 1 || spec.memoryMiB < 64 { fail(usage) }

    let machine: Machine
    do {
        machine = try Machine(spec: spec)
        try machine.start()
    } catch {
        fail(error.localizedDescription)
    }
    print("vzvmm: VM started")
    onTerminationSignal { sig in
        print("vzvmm: signal \(sig), stopping VM")
        machine.stop()
    }
    let deadline: DispatchTime? = timeout > 0 ? .now() + timeout : nil
    if !machine.wait(timeout: deadline) {
        print("vzvmm: timeout, stopping VM")
        machine.stop()
    }
    if let e = machine.exitError {
        print("vzvmm: VM stopped with error: \(e.localizedDescription)")
        return 1
    }
    print("vzvmm: VM stopped")
    return 0
}

var terminationSignals: sigset_t = {
    var s = sigset_t()
    sigemptyset(&s)
    sigaddset(&s, SIGINT)
    sigaddset(&s, SIGTERM)
    return s
}()

/// Runs handler on a dedicated thread for each SIGINT or SIGTERM. The signals
/// are blocked in every thread (see below), so only sigwait sees them.
func onTerminationSignal(_ handler: @escaping (Int32) -> Void) {
    Thread.detachNewThread {
        while true {
            var sig: Int32 = 0
            if sigwait(&terminationSignals, &sig) == 0 { handler(sig) }
        }
    }
}

// Block the termination signals before any other thread starts, so that every
// thread (including Virtualization.framework's) inherits the mask.
pthread_sigmask(SIG_BLOCK, &terminationSignals, nil)
signal(SIGPIPE, SIG_IGN)
setvbuf(stdout, nil, _IOLBF, 0)
let argv = CommandLine.arguments
guard argv.count >= 2 else { fail(usage) }
switch argv[1] {
case "boot": exit(bootMain(Array(argv.dropFirst(2))))
default: fail(usage)
}
