// Project OWN Desktop for Mac (Open Web Node, on your own Mac).
//
// Runs Project OWN on this Mac, inside its own small Linux system: a virtual
// machine made with Apple's Virtualization framework, so there's nothing else
// to install. You build sites locally with the same stack as your server:
// OpenLiteSpeed, PHP, MariaDB, Node.js, Python, the same panel. Sites open in
// your browser at NAME.localhost, with no hosts file to edit.
//
// How the Mac reaches the Linux system: through a virtual socket (vsock)
// between the two, not over a network. The app listens on this Mac's own
// loopback (127.0.0.1 and ::1, ports 80, 443 and 8443) and passes each
// connection on; in Linux, systemd hands it to the web server or the panel.
// Commands go the same way, over SSH with a key made on this Mac, and so do
// the sites' files, which show up in Finder as "Project OWN Sites".
//
// Build: build.sh, with Apple's Swift compiler. One file, no dependencies.
//
// Licence: AGPL-3.0, like the rest of Project OWN.

import AppKit
import CryptoKit
import Virtualization

// ------------------------------------------------------------------ what it runs

// The official Debian 13 image for virtual machines, pinned to its SHA-512
// (https://cloud.debian.org/images/cloud/trixie/).
enum Debian {
    static let build = "20261217-2695"
    static let sha512 = "01c43b2d68fdf077706b2bb8fff92a47937314d2f862cecfd1d7eab9cba7fe40d58c2bcc80cbe04bb77c2d0876b6448cc5ba23384ea2749af40c1b632c1ef094"
    static var url: URL {
        URL(string: "https://cloud.debian.org/images/cloud/trixie/\(build)/debian-13-genericcloud-arm64-\(build).tar.xz")!
    }
}

let installURL = "https://zaimzamzuri.my/project-own/install"
let helpURL = "https://github.com/zaimzamzuri/project-own"
let panelPort: UInt16 = 8443
let env = ProcessInfo.processInfo.environment
let appVersion = Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? "0"

struct Trouble: LocalizedError {
    let text: String
    init(_ text: String) { self.text = text }
    var errorDescription: String? { text }
}

// ------------------------------------------------------------------ its files

// Everything the app keeps is in one folder of yours, which Remove deletes.
enum Files {
    static let folder: URL = {
        let dir = env["OWN_DESKTOP_HOME"].map { URL(fileURLWithPath: $0, isDirectory: true) }
            ?? FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent("Library/Application Support/Project OWN Desktop", isDirectory: true)
        make(dir)
        return dir
    }()

    static func make(_ dir: URL) {
        try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
    }

    static func at(_ name: String) -> URL { folder.appendingPathComponent(name) }
    static func has(_ name: String) -> Bool { FileManager.default.fileExists(atPath: at(name).path) }

    static let disk = "disk.img", ready = "ready", key = "key", seed = "seed.iso", sshConfig = "ssh_config"

    // A Unix socket's path can be 103 characters at most.
    private static func socket(_ name: String) -> String {
        let p = at(name).path
        return p.utf8.count < 100 ? p : NSTemporaryDirectory() + "own-" + name
    }
    static let sshSocket = socket("ssh.sock"), filesSocket = socket("nfs.sock")
}

// The choices in the window, kept in settings.json. 0 means automatic.
struct Settings: Codable {
    var memoryMB = 0
    var cpus = 0
    var diskGB = 64
    var keepAwake = false
    var theme = "" // "light" or "dark"; empty follows the Mac

    init() {}

    // One that's missing, as after an update brought a new one, keeps its default.
    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        memoryMB = (try? c.decodeIfPresent(Int.self, forKey: .memoryMB)) ?? memoryMB
        cpus = (try? c.decodeIfPresent(Int.self, forKey: .cpus)) ?? cpus
        diskGB = (try? c.decodeIfPresent(Int.self, forKey: .diskGB)) ?? diskGB
        keepAwake = (try? c.decodeIfPresent(Bool.self, forKey: .keepAwake)) ?? keepAwake
        theme = (try? c.decodeIfPresent(String.self, forKey: .theme)) ?? theme
    }

    static var now: Settings = {
        guard let d = try? Data(contentsOf: Files.at("settings.json")), let s = try? JSONDecoder().decode(Settings.self, from: d) else { return Settings() }
        return s
    }()

    static func change(_ f: (inout Settings) -> Void) {
        f(&now)
        let e = JSONEncoder()
        e.outputFormatting = [.prettyPrinted, .sortedKeys]
        try? e.encode(now).write(to: Files.at("settings.json"), options: .atomic)
    }

    // A quarter of this Mac's memory, from 2 to 4 GB. Linux takes it only as
    // it needs it.
    static var automaticMB: Int { min(max(Int(ProcessInfo.processInfo.physicalMemory / 4 / 1_048_576), 2048), 4096) }
    var memoryInUse: Int { memoryMB > 0 ? memoryMB : Settings.automaticMB }
    var cpusInUse: Int { cpus > 0 ? cpus : max(2, min(4, ProcessInfo.processInfo.activeProcessorCount)) }
}

// ------------------------------------------------------------------ running programs

enum Tool {
    // run waits for a program and returns its exit code; each line it prints
    // goes to onLine. input goes to its standard input.
    @discardableResult
    static func run(_ path: String, _ args: [String], input: String? = nil, onLine: ((String) -> Void)? = nil) -> Int32 {
        let p = Process(), out = Pipe(), inn = Pipe()
        p.executableURL = URL(fileURLWithPath: path)
        p.arguments = args
        p.standardOutput = out
        p.standardError = out
        p.standardInput = inn
        do { try p.run() } catch {
            onLine?("Couldn't run \(path): \(error.localizedDescription)")
            return -1
        }
        if let input {
            DispatchQueue.global().async {
                try? inn.fileHandleForWriting.write(contentsOf: Data(input.utf8))
                try? inn.fileHandleForWriting.close()
            }
        } else {
            try? inn.fileHandleForWriting.close()
        }
        var rest = Data()
        while true {
            let d = out.fileHandleForReading.availableData
            if d.isEmpty { break }
            rest.append(d)
            while let nl = rest.firstIndex(of: 10) {
                onLine?(clean(String(decoding: rest[rest.startIndex..<nl], as: UTF8.self)))
                rest.removeSubrange(rest.startIndex...nl)
            }
        }
        if !rest.isEmpty { onLine?(clean(String(decoding: rest, as: UTF8.self))) }
        p.waitUntilExit()
        return p.terminationStatus
    }

    static func output(_ path: String, _ args: [String], input: String? = nil) -> (code: Int32, lines: [String]) {
        var lines: [String] = []
        let code = run(path, args, input: input) { lines.append($0) }
        return (code, lines)
    }

    // Terminal colours out, so the log stays readable; of a line that
    // redraws itself, the last.
    static func clean(_ s: String) -> String {
        let plain = s.replacingOccurrences(of: "\u{1b}\\[[0-9;?]*[A-Za-z]", with: "", options: .regularExpression)
        return plain.split(separator: "\r").last.map(String.init) ?? ""
    }
}

// ------------------------------------------------------------------ the Linux system

final class Linux: NSObject, VZVirtualMachineDelegate {
    static let shared = Linux()

    // The machine, while it runs. Only touched on the main thread, which is
    // the queue Virtualization uses.
    private var machine: VZVirtualMachine?
    private var forwards: [Forward] = []
    var changed: () -> Void = {}

    private(set) var since = Date.distantPast // when it last started

    var isRunning: Bool { onMain { machine != nil } }

    private func onMain<T>(_ f: () -> T) -> T { Thread.isMainThread ? f() : DispatchQueue.main.sync(execute: f) }

    // ---- making it

    // make downloads Debian, checks it, and prepares its disk, its key and
    // the settings it reads on its first start.
    func make(_ say: @escaping (String) -> Void) throws {
        guard VZVirtualMachine.isSupported else { throw Trouble("This Mac can't run virtual machines.") }
        let fm = FileManager.default
        let archive = Files.at("debian.tar.xz"), unpack = Files.at("unpack")
        if !Files.has(Files.disk) {
            let free = (try? Files.folder.resourceValues(forKeys: [.volumeAvailableCapacityForImportantUsageKey]).volumeAvailableCapacityForImportantUsage) ?? nil
            if let free, free < 10_000_000_000 { throw Trouble("It needs 10 GB of free disk space; this Mac has \(free / 1_000_000_000) GB.") }
            say("Downloading Debian 13 from debian.org (about 215 MB)…")
            var told = 0
            try Download.get(Debian.url, to: archive) { pct in
                if pct >= told + 20 { told = pct / 20 * 20; say("  \(told)%") }
            }
            say("Checking it…")
            guard try Download.sha512(archive) == Debian.sha512 else {
                try? fm.removeItem(at: archive)
                throw Trouble("The Debian download doesn't match its SHA-512, so it wasn't used. Try again.")
            }
            try? fm.removeItem(at: unpack)
            Files.make(unpack)
            let r = Tool.output("/usr/bin/tar", ["-xf", archive.path, "-C", unpack.path])
            let raw = unpack.appendingPathComponent("disk.raw")
            guard r.code == 0, fm.fileExists(atPath: raw.path) else { throw Trouble("Debian didn't unpack: " + r.lines.suffix(2).joined(separator: " ")) }
            // Room to grow: the file takes only the space that's used.
            let h = try FileHandle(forWritingTo: raw)
            try h.truncate(atOffset: UInt64(max(Settings.now.diskGB, 8)) << 30)
            try h.close()
            try? fm.removeItem(at: Files.at("efi.vars"))
            try fm.moveItem(at: raw, to: Files.at(Files.disk))
            try? fm.removeItem(at: unpack)
            try? fm.removeItem(at: archive)
        }
        if !Files.has(Files.key) {
            Tool.run("/usr/bin/ssh-keygen", ["-q", "-t", "ed25519", "-N", "", "-C", "Project OWN Desktop", "-f", Files.at(Files.key).path])
        }
        try writeSeed()
    }

    // writeSeed makes the small read-only disk Debian's cloud-init reads on
    // the first start: this Mac's key, and the sockets the Mac reaches it by.
    private func writeSeed() throws {
        let key = try String(contentsOf: Files.at(Files.key + ".pub"), encoding: .utf8).trimmingCharacters(in: .whitespacesAndNewlines)
        let units: [(String, String)] = [
            ("/etc/own-desktop/key.pub", key + "\n"),
            // Its own settings, so changing the server's SSH settings in the
            // panel can't lock the app out.
            ("/etc/own-desktop/sshd_config", """
            # SSH from Project OWN Desktop on this Mac, through a virtual socket only.
            HostKey /etc/ssh/ssh_host_ed25519_key
            AuthorizedKeysFile /etc/own-desktop/key.pub
            PermitRootLogin prohibit-password
            PasswordAuthentication no
            KbdInteractiveAuthentication no
            AcceptEnv LANG LC_* TERM
            Subsystem sftp internal-sftp

            """),
            ("/etc/systemd/system/own-desktop-ssh.socket", """
            [Unit]
            Description=SSH from Project OWN Desktop on this Mac
            [Socket]
            ListenStream=vsock::2222
            Accept=yes
            MaxConnections=64
            [Install]
            WantedBy=sockets.target

            """),
            ("/etc/systemd/system/own-desktop-ssh@.service", """
            [Unit]
            Description=An SSH session from Project OWN Desktop on this Mac
            [Service]
            ExecStart=-/usr/sbin/sshd -i -f /etc/own-desktop/sshd_config
            RuntimeDirectory=sshd
            RuntimeDirectoryMode=0755
            RuntimeDirectoryPreserve=yes
            StandardInput=socket
            StandardError=journal
            KillMode=process

            """),
            ("/etc/systemd/system/own-desktop@.socket", """
            [Unit]
            Description=Port %i from this Mac
            [Socket]
            ListenStream=vsock::%i
            Service=own-desktop@%i.service
            [Install]
            WantedBy=sockets.target

            """),
            ("/etc/systemd/system/own-desktop@.service", """
            [Unit]
            Description=Port %i from this Mac
            [Service]
            ExecStart=/usr/lib/systemd/systemd-socket-proxyd --connections-max=2048 127.0.0.1:%i
            LimitNOFILE=16384
            DynamicUser=yes
            NoNewPrivileges=yes

            """),
        ]
        let share = """
        #!/bin/sh
        # Shares each site's folder with this Mac (through a virtual socket only),
        # as the site's own user: a file made or changed on the Mac is the site's.
        out=/etc/exports.d/own-desktop.exports
        new=$(for d in /srv/own/sites/*/; do
          d=${d%/}; u=$(stat -c %u "$d" 2>/dev/null) || continue
          [ "$u" != 0 ] || continue
          echo "\"$d\" 127.0.0.1(rw,async,no_subtree_check,insecure,all_squash,anonuid=$u,anongid=$(stat -c %g "$d"))"
        done)
        [ "$new" != "$(cat "$out" 2>/dev/null)" ] || exit 0
        echo "$new" > "$out"
        exportfs -ra

        """
        let more: [(String, String, String)] = [
            ("/usr/local/sbin/own-desktop-share", "0755", share),
            ("/etc/nfs.conf.d/own-desktop.conf", "0644", "[nfsd]\nhost=127.0.0.1\nvers3=n\nvers4=y\nudp=n\ntcp=y\nthreads=8\n"),
            // After a start, a file server makes everyone wait 90 seconds before
            // opening files, for clients from before to come back first. This
            // Mac is its only client, and always starts anew.
            ("/etc/systemd/system/nfs-server.service.d/own-desktop.conf", "0644", "[Service]\nExecStartPost=-/bin/sh -c 'echo Y > /proc/fs/nfsd/v4_end_grace'\n"),
            ("/etc/systemd/system/own-desktop-share.service", "0644", """
            [Unit]
            Description=Share the sites' folders with this Mac
            After=nfs-server.service
            [Service]
            Type=oneshot
            ExecStartPre=/bin/sleep 2
            ExecStart=/usr/local/sbin/own-desktop-share
            [Install]
            WantedBy=multi-user.target

            """),
            ("/etc/systemd/system/own-desktop-share.path", "0644", """
            [Unit]
            Description=Notice new sites, to share their folders with this Mac
            [Path]
            PathChanged=/srv/own/sites
            [Install]
            WantedBy=multi-user.target

            """),
        ]
        var user = "#cloud-config\nhostname: own-desktop\nmanage_etc_hosts: true\nssh_pwauth: false\ntimezone: \(TimeZone.current.identifier)\nwrite_files:\n"
        for (path, text) in units {
            user += "  - path: \(path)\n    encoding: b64\n    content: \(Data(text.utf8).base64EncodedString())\n"
        }
        for (path, mode, text) in more {
            user += "  - path: \(path)\n    permissions: '\(mode)'\n    encoding: b64\n    content: \(Data(text.utf8).base64EncodedString())\n"
        }
        user += "runcmd:\n"
        // Nothing needs SSH over the network here: only this Mac could reach it.
        user += "  - systemctl disable --now ssh.service ssh.socket\n"
        user += "  - systemctl daemon-reload\n"
        user += "  - systemctl enable --now own-desktop-ssh.socket own-desktop@80.socket own-desktop@443.socket own-desktop@8443.socket own-desktop@2049.socket\n"
        let dir = Files.at("seed"), fm = FileManager.default
        try? fm.removeItem(at: dir)
        Files.make(dir)
        try user.write(to: dir.appendingPathComponent("user-data"), atomically: true, encoding: .utf8)
        try "instance-id: own-desktop\nlocal-hostname: own-desktop\n".write(to: dir.appendingPathComponent("meta-data"), atomically: true, encoding: .utf8)
        try? fm.removeItem(at: Files.at(Files.seed))
        let r = Tool.output("/usr/bin/hdiutil", ["makehybrid", "-quiet", "-iso", "-joliet", "-default-volume-name", "cidata", "-o", Files.at(Files.seed).path, dir.path])
        try? fm.removeItem(at: dir)
        guard r.code == 0, Files.has(Files.seed) else { throw Trouble("Couldn't write its first settings: " + r.lines.suffix(2).joined(separator: " ")) }
    }

    // ---- starting and stopping it

    private func configuration() throws -> VZVirtualMachineConfiguration {
        let c = VZVirtualMachineConfiguration()
        c.cpuCount = min(max(Settings.now.cpusInUse, VZVirtualMachineConfiguration.minimumAllowedCPUCount), VZVirtualMachineConfiguration.maximumAllowedCPUCount)
        c.memorySize = min(max(UInt64(Settings.now.memoryInUse) << 20, VZVirtualMachineConfiguration.minimumAllowedMemorySize), VZVirtualMachineConfiguration.maximumAllowedMemorySize)

        // The same machine every time: its ID, its start-up settings and its
        // network address are kept.
        let platform = VZGenericPlatformConfiguration()
        let idFile = Files.at("machine.id")
        if let d = try? Data(contentsOf: idFile), let id = VZGenericMachineIdentifier(dataRepresentation: d) {
            platform.machineIdentifier = id
        } else {
            try platform.machineIdentifier.dataRepresentation.write(to: idFile)
        }
        c.platform = platform
        let boot = VZEFIBootLoader(), vars = Files.at("efi.vars")
        boot.variableStore = Files.has("efi.vars") ? VZEFIVariableStore(url: vars) : try VZEFIVariableStore(creatingVariableStoreAt: vars)
        c.bootLoader = boot

        // Cached, because Linux on Apple's virtual disks has lost data without it.
        let disk = try VZDiskImageStorageDeviceAttachment(url: Files.at(Files.disk), readOnly: false, cachingMode: .cached, synchronizationMode: .fsync)
        c.storageDevices = [VZVirtioBlockDeviceConfiguration(attachment: disk)]
        if !Files.has(Files.ready), Files.has(Files.seed) {
            let seed = try VZDiskImageStorageDeviceAttachment(url: Files.at(Files.seed), readOnly: true)
            c.storageDevices.append(VZVirtioBlockDeviceConfiguration(attachment: seed))
        }

        let net = VZVirtioNetworkDeviceConfiguration(), macFile = Files.at("mac")
        net.attachment = VZNATNetworkDeviceAttachment()
        if let s = try? String(contentsOf: macFile, encoding: .utf8), let mac = VZMACAddress(string: s) {
            net.macAddress = mac
        } else {
            try net.macAddress.string.write(to: macFile, atomically: true, encoding: .utf8)
        }
        c.networkDevices = [net]
        c.socketDevices = [VZVirtioSocketDeviceConfiguration()]
        c.entropyDevices = [VZVirtioEntropyDeviceConfiguration()]
        c.memoryBalloonDevices = [VZVirtioTraditionalMemoryBalloonDeviceConfiguration()]
        // What Linux writes while it starts, for when something goes wrong.
        let serial = VZVirtioConsoleDeviceSerialPortConfiguration()
        serial.attachment = try VZFileSerialPortAttachment(url: Files.at("console.log"), append: false)
        c.serialPorts = [serial]
        try c.validate()
        return c
    }

    func start() throws {
        if isRunning { return }
        let c = try configuration()
        var failure: Error?
        let done = DispatchSemaphore(value: 0)
        DispatchQueue.main.async {
            let m = VZVirtualMachine(configuration: c)
            m.delegate = self
            self.machine = m
            m.start { result in
                if case .failure(let e) = result {
                    failure = e
                    self.machine = nil
                }
                done.signal()
            }
        }
        done.wait()
        if let failure { throw Trouble("Linux didn't start: \(failure.localizedDescription)") }
        since = Date()
        writeSSHConfig()
        openForwards()
        changed()
    }

    // stop asks Linux to shut down properly, and only cuts it off if it
    // hasn't in 45 seconds.
    func stop() {
        guard isRunning else { return }
        Sites.unmount()
        shell("systemctl poweroff")
        for _ in 0..<90 where isRunning { usleep(500_000) }
        if isRunning {
            let done = DispatchSemaphore(value: 0)
            DispatchQueue.main.async {
                guard let m = self.machine else { done.signal(); return }
                m.stop { _ in self.machine = nil; done.signal() }
            }
            _ = done.wait(timeout: .now() + 10)
        }
        closeForwards()
        changed()
    }

    func guestDidStop(_ virtualMachine: VZVirtualMachine) { ended() }
    func virtualMachine(_ virtualMachine: VZVirtualMachine, didStopWithError error: Error) {
        lastTrouble = error.localizedDescription
        ended()
    }

    private(set) var lastTrouble = ""

    private func ended() {
        machine = nil
        DispatchQueue.global().async { Sites.unmount() }
        closeForwards()
        changed()
    }

    // ---- reaching it

    // connect opens a virtual socket to a port in Linux; done gets it, or nil.
    func connect(_ port: UInt32, _ done: @escaping (VZVirtioSocketConnection?) -> Void) {
        DispatchQueue.main.async {
            guard let dev = self.machine?.socketDevices.first as? VZVirtioSocketDevice else { done(nil); return }
            dev.connect(toPort: port) { result in done(try? result.get()) }
        }
    }

    private(set) var busyPorts: [UInt16] = []

    private func openForwards() {
        var list: [Forward] = [], busy: [UInt16] = []
        for (path, port) in [(Files.sshSocket, 2222), (Files.filesSocket, 2049)] as [(String, UInt32)] {
            if let f = Forward(path: path, to: port) { list.append(f) }
        }
        for port: UInt16 in [80, 443, panelPort] {
            let both = [Forward(port: port, v6: false), Forward(port: port, v6: true)].compactMap { $0 }
            if both.isEmpty { busy.append(port) }
            list += both
        }
        onMain { forwards = list; busyPorts = busy }
    }

    private func closeForwards() { onMain { forwards.forEach { $0.close() }; forwards = [] } }

    private func writeSSHConfig() {
        let text = """
        # Written by Project OWN Desktop. In Terminal:  ssh -F "\(Files.at(Files.sshConfig).path)" own-desktop
        Host own-desktop
          User root
          IdentityFile "\(Files.at(Files.key).path)"
          IdentitiesOnly yes
          ProxyCommand /usr/bin/nc -U '\(Files.sshSocket)'
          UserKnownHostsFile "\(Files.at("known_hosts").path)"
          StrictHostKeyChecking accept-new
          LogLevel ERROR
          ServerAliveInterval 20

        """
        try? text.write(to: Files.at(Files.sshConfig), atomically: true, encoding: .utf8)
    }

    // shell runs a script in Linux as root, and returns its exit code.
    @discardableResult
    func shell(_ script: String, onLine: ((String) -> Void)? = nil) -> Int32 {
        Tool.run("/usr/bin/ssh", ["-F", Files.at(Files.sshConfig).path, "-o", "ConnectTimeout=15", "own-desktop", "bash -s"], input: script, onLine: onLine)
    }

    // answers says whether commands can run in it yet, waiting up to seconds.
    func answers(within seconds: Int) -> Bool {
        let end = Date().addingTimeInterval(TimeInterval(seconds))
        while Date() < end && isRunning {
            if shell("true") == 0 { return true }
            usleep(1_000_000)
        }
        return false
    }

    // remove deletes the Linux system with everything in it.
    func remove() {
        stop()
        // All but the lock that keeps this the only copy open.
        let all = (try? FileManager.default.contentsOfDirectory(at: Files.folder, includingPropertiesForKeys: nil)) ?? []
        for f in all where f.lastPathComponent != "lock" { try? FileManager.default.removeItem(at: f) }
    }
}

// ------------------------------------------------------------------ the sites' files, in Finder

// Sites is the folder on this Mac that shows the sites' files while Project
// OWN runs: an NFS share from Linux through a socket only you can open, which
// macOS lets you mount with no password. It's empty, and gone, when stopped.
enum Sites {
    static let folder = env["OWN_DESKTOP_SITES"].map { URL(fileURLWithPath: $0, isDirectory: true) }
        ?? FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent("Project OWN Sites", isDirectory: true)
    private static let lock = NSLock()

    static var isMounted: Bool {
        var s = statfs()
        guard statfs(folder.path, &s) == 0 else { return false }
        return withUnsafeBytes(of: &s.f_fstypename) { String(decoding: $0.prefix { $0 != 0 }, as: UTF8.self) } == "nfs"
    }

    // mount shows the folder. Until there's a site, there's nothing to show.
    static func mount() throws {
        lock.lock()
        defer { lock.unlock() }
        if isMounted { return }
        let fm = FileManager.default
        if let there = try? fm.contentsOfDirectory(atPath: folder.path), there.contains(where: { $0 != ".DS_Store" }) {
            throw Trouble("There's already a folder called \(folder.lastPathComponent) in your home folder, with files in it. Move or rename it, then try again.")
        }
        try fm.createDirectory(at: folder, withIntermediateDirectories: true)
        let r = Tool.output("/sbin/mount_nfs", ["-o", "vers=4,proto=ticotsord,port=\(Files.filesSocket),nobrowse,nodev,nosuid,soft,intr,timeo=50,deadtimeout=45,nocallback,nonegnamecache,actimeo=1",
                                               "<\(Files.filesSocket)>:/srv/own/sites", folder.path])
        if r.code != 0 {
            rmdir(folder.path)
            throw Trouble("Couldn't show the sites' files: " + (r.lines.last ?? "code \(r.code)"))
        }
    }

    static func unmount() {
        lock.lock()
        defer { lock.unlock() }
        // asked of the list, not the folder: a dead one answers slowly
        let mounted = { Tool.output("/sbin/mount", []).lines.contains { $0.contains(" on \(folder.path) (nfs") } }
        if mounted() { Tool.run("/sbin/umount", ["-f", folder.path]) }
        if !mounted() { rmdir(folder.path) } // only goes if it's empty
    }
}

// ------------------------------------------------------------------ passing connections on

// Forward listens on this Mac and passes each connection to a port in Linux.
//
// Only this Mac may connect. The panel's port listens on the loopback
// addresses alone. macOS lets nobody but an administrator do that for ports
// under 1024: for 80 and 443 it's every address or none, so there each
// connection is checked, and one from anywhere else is closed unanswered.
final class Forward {
    private var fd: Int32 = -1
    private let target: UInt32
    private let network: Bool

    init?(port: UInt16, v6: Bool) {
        target = UInt32(port)
        network = true
        guard let s = Forward.listening(port, v6, everywhere: false) ?? (port < 1024 ? Forward.listening(port, v6, everywhere: true) : nil) else { return nil }
        fd = s
        serve()
    }

    private static func listening(_ port: UInt16, _ v6: Bool, everywhere: Bool) -> Int32? {
        let s = socket(v6 ? AF_INET6 : AF_INET, SOCK_STREAM, 0)
        guard s >= 0 else { return nil }
        var on: Int32 = 1
        setsockopt(s, SOL_SOCKET, SO_REUSEADDR, &on, 4)
        let bound: Bool
        if v6 {
            setsockopt(s, IPPROTO_IPV6, IPV6_V6ONLY, &on, 4)
            var a = sockaddr_in6()
            a.sin6_len = UInt8(MemoryLayout<sockaddr_in6>.size)
            a.sin6_family = sa_family_t(AF_INET6)
            a.sin6_port = port.bigEndian
            a.sin6_addr = everywhere ? in6addr_any : in6addr_loopback
            bound = withUnsafePointer(to: &a) { $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { bind(s, $0, socklen_t(MemoryLayout<sockaddr_in6>.size)) } } == 0
        } else {
            var a = sockaddr_in()
            a.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
            a.sin_family = sa_family_t(AF_INET)
            a.sin_port = port.bigEndian
            a.sin_addr.s_addr = everywhere ? INADDR_ANY : INADDR_LOOPBACK.bigEndian
            bound = withUnsafePointer(to: &a) { $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { bind(s, $0, socklen_t(MemoryLayout<sockaddr_in>.size)) } } == 0
        }
        guard bound, listen(s, 256) == 0 else { Darwin.close(s); return nil }
        return s
    }

    // fromThisMac says whether both ends of a connection are loopback
    // addresses, which only this Mac has.
    private static func fromThisMac(_ c: Int32) -> Bool {
        for end in [getpeername, getsockname] {
            var a = sockaddr_storage(), n = socklen_t(MemoryLayout<sockaddr_storage>.size)
            let local = withUnsafeMutablePointer(to: &a) { p -> Bool in
                guard p.withMemoryRebound(to: sockaddr.self, capacity: 1, { end(c, $0, &n) }) == 0 else { return false }
                switch Int32(p.pointee.ss_family) {
                case AF_INET:
                    return p.withMemoryRebound(to: sockaddr_in.self, capacity: 1) { UInt32(bigEndian: $0.pointee.sin_addr.s_addr) >> 24 == 127 }
                case AF_INET6:
                    return p.withMemoryRebound(to: sockaddr_in6.self, capacity: 1) { x in
                        withUnsafeBytes(of: x.pointee.sin6_addr) { $0.dropLast().allSatisfy { $0 == 0 } && $0.last == 1 }
                    }
                default: return false
                }
            }
            if !local { return false }
        }
        return true
    }

    init?(path: String, to port: UInt32) {
        target = port
        network = false
        let s = socket(AF_UNIX, SOCK_STREAM, 0)
        guard s >= 0 else { return nil }
        unlink(path)
        var a = sockaddr_un()
        a.sun_family = sa_family_t(AF_UNIX)
        withUnsafeMutableBytes(of: &a.sun_path) { to in _ = path.utf8CString.withUnsafeBytes { from in memcpy(to.baseAddress!, from.baseAddress!, min(from.count, to.count - 1)) } }
        let ok = withUnsafePointer(to: &a) { $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { bind(s, $0, socklen_t(MemoryLayout<sockaddr_un>.size)) } } == 0
        guard ok, chmod(path, 0o600) == 0, listen(s, 64) == 0 else { Darwin.close(s); return nil }
        fd = s
        serve()
    }

    func close() {
        if fd >= 0 { shutdown(fd, SHUT_RDWR); Darwin.close(fd) }
        fd = -1
    }

    private func serve() {
        let s = fd, port = target, network = network
        Thread.detachNewThread {
            while true {
                let c = accept(s, nil, nil)
                if c < 0 {
                    if errno == EINTR || errno == ECONNABORTED { continue }
                    if errno == EMFILE || errno == ENFILE { usleep(100_000); continue }
                    return
                }
                if network && !Forward.fromThisMac(c) { Darwin.close(c); continue }
                Linux.shared.connect(port) { conn in
                    guard let conn else { Darwin.close(c); return }
                    Forward.join(c, conn)
                }
            }
        }
    }

    // join copies both ways until both sides are done.
    private static func join(_ c: Int32, _ conn: VZVirtioSocketConnection) {
        let g = conn.fileDescriptor
        for f in [c, g] { _ = fcntl(f, F_SETFL, fcntl(f, F_GETFL) & ~O_NONBLOCK) }
        var on: Int32 = 1
        setsockopt(c, IPPROTO_TCP, TCP_NODELAY, &on, 4)
        let both = DispatchGroup()
        for (from, to) in [(c, g), (g, c)] {
            both.enter()
            Thread.detachNewThread { copy(from, to); both.leave() }
        }
        both.notify(queue: .global()) {
            Darwin.close(c)
            DispatchQueue.main.async { conn.close() }
        }
    }

    private static func copy(_ from: Int32, _ to: Int32) {
        let size = 65536
        let buf = UnsafeMutableRawPointer.allocate(byteCount: size, alignment: 16)
        defer { buf.deallocate() }
        reading: while true {
            let n = read(from, buf, size)
            if n < 0 && errno == EINTR { continue }
            if n <= 0 { break }
            var sent = 0
            while sent < n {
                let w = write(to, buf + sent, n - sent)
                if w < 0 && errno == EINTR { continue }
                if w <= 0 { shutdown(from, SHUT_RD); break reading }
                sent += w
            }
        }
        shutdown(to, SHUT_WR)
    }
}

// ------------------------------------------------------------------ downloads

final class Download: NSObject, URLSessionDownloadDelegate {
    private let to: URL, onPercent: (Int) -> Void
    private let done = DispatchSemaphore(value: 0)
    private var error: Error?

    private init(_ to: URL, _ onPercent: @escaping (Int) -> Void) { self.to = to; self.onPercent = onPercent }

    // get downloads a file, carrying on where it stopped if the connection
    // breaks (three times).
    static func get(_ url: URL, to: URL, onPercent: @escaping (Int) -> Void) throws {
        var resume: Data?, last: Error = Trouble("The download didn't start.")
        for _ in 0..<3 {
            let d = Download(to, onPercent)
            let s = URLSession(configuration: .ephemeral, delegate: d, delegateQueue: nil)
            defer { s.invalidateAndCancel() }
            let t = resume.map { s.downloadTask(withResumeData: $0) } ?? s.downloadTask(with: url)
            t.resume()
            d.done.wait()
            guard let e = d.error else { return }
            last = e
            resume = (e as NSError).userInfo[NSURLSessionDownloadTaskResumeData] as? Data
            if e is Trouble { break }
            sleep(3)
        }
        throw Trouble("The download stopped: \(last.localizedDescription)")
    }

    func urlSession(_ session: URLSession, downloadTask: URLSessionDownloadTask, didWriteData: Int64, totalBytesWritten: Int64, totalBytesExpectedToWrite: Int64) {
        if totalBytesExpectedToWrite > 0 { onPercent(Int(totalBytesWritten * 100 / totalBytesExpectedToWrite)) }
    }

    func urlSession(_ session: URLSession, downloadTask: URLSessionDownloadTask, didFinishDownloadingTo location: URL) {
        let code = (downloadTask.response as? HTTPURLResponse)?.statusCode ?? 0
        guard code == 200 || code == 206 else {
            error = Trouble(code == 404 ? "that Debian isn't on debian.org any more; update Project OWN Desktop, then try again" : "the server answered \(code)")
            return
        }
        do {
            try? FileManager.default.removeItem(at: to)
            try FileManager.default.moveItem(at: location, to: to)
        } catch { self.error = error }
    }

    func urlSession(_ session: URLSession, task: URLSessionTask, didCompleteWithError error: Error?) {
        if let error { self.error = error }
        done.signal()
    }

    static func sha512(_ file: URL) throws -> String {
        let h = try FileHandle(forReadingFrom: file)
        defer { try? h.close() }
        var sum = SHA512()
        while let d = try h.read(upToCount: 4 << 20), !d.isEmpty { sum.update(data: d) }
        return sum.finalize().map { String(format: "%02x", $0) }.joined()
    }
}

// ------------------------------------------------------------------ the window

extension NSColor {
    static func pair(_ light: Int, _ dark: Int) -> NSColor {
        func c(_ v: Int) -> NSColor { NSColor(srgbRed: CGFloat(v >> 16 & 255) / 255, green: CGFloat(v >> 8 & 255) / 255, blue: CGFloat(v & 255) / 255, alpha: 1) }
        return NSColor(name: nil) { $0.bestMatch(from: [.aqua, .darkAqua]) == .darkAqua ? c(dark) : c(light) }
    }
    static let paper = pair(0xF2EFE7, 0x1B1A14), ink = pair(0x16150F, 0xF2EFE7), muted = pair(0x5F5B50, 0xB4AE9E)
    static let signal = pair(0xC43A20, 0xC8412A), signalText = pair(0xB5341B, 0xFF7A5F), good = pair(0x1F6B3D, 0x6FCF97)
}

final class App: NSObject, NSApplicationDelegate, NSWindowDelegate {
    private var window: NSWindow!
    private var tray: NSStatusItem!
    private let dot = NSTextField(labelWithString: "●"), status = NSTextField(labelWithString: "Checking…")
    private let hint = NSTextField(wrappingLabelWithString: ""), log = NSTextView()
    private var setup: NSButton!, open: NSButton!, start: NSButton!, folder: NSButton!, terminal: NSButton!
    private var atLogin: NSButton!, awake: NSButton!, memory: NSPopUpButton!, theme: NSPopUpButton!
    private var trayStart: NSMenuItem!
    private var busy = false, up = false, told = false
    private var poll: Timer?
    private var activity: NSObjectProtocol?, noSleep: NSObjectProtocol?
    private let work = DispatchQueue(label: "work")
    private let siteLock = NSLock()
    private var lastLook = Date.distantPast
    private let hidden = CommandLine.arguments.contains("--hidden")

    func applicationDidFinishLaunching(_ n: Notification) {
        makeMenu()
        wear()
        makeWindow()
        makeTray()
        Linux.shared.changed = { [weak self] in DispatchQueue.main.async { self?.refresh() } }
        NSWorkspace.shared.notificationCenter.addObserver(forName: NSWorkspace.didWakeNotification, object: nil, queue: nil) { [weak self] _ in
            // Linux's clock stood still while the Mac slept.
            self?.work.async { if Linux.shared.isRunning { Linux.shared.shell("date -u -s @\(Int(Date().timeIntervalSince1970)) >/dev/null") } }
        }
        say("Project OWN Desktop \(appVersion). Project OWN stands for Open Web Node.")
        if !hidden { show() }
        refresh()
        poll = Timer.scheduledTimer(withTimeInterval: 4, repeats: true) { [weak self] _ in self?.tick() }
        // A crash can leave the sites' folder behind, with nothing in it answering.
        work.async { if !Linux.shared.isRunning { Sites.unmount() } }
        // Opened at login, or after an update: bring Project OWN up too.
        if (hidden || CommandLine.arguments.contains("--start")) && Files.has(Files.ready) { run { try self.startAndWait() } }
    }

    // ---- building it

    private func makeMenu() {
        let bar = NSMenu()
        let app = NSMenuItem(), edit = NSMenuItem(), win = NSMenuItem()
        let a = NSMenu(), e = NSMenu(title: "Edit"), w = NSMenu(title: "Window")
        a.addItem(withTitle: "About Project OWN Desktop", action: #selector(NSApplication.orderFrontStandardAboutPanel(_:)), keyEquivalent: "")
        a.addItem(.separator())
        a.addItem(withTitle: "Hide Project OWN Desktop", action: #selector(NSApplication.hide(_:)), keyEquivalent: "h")
        a.addItem(withTitle: "Quit (stops Project OWN)", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
        e.addItem(withTitle: "Copy", action: #selector(NSText.copy(_:)), keyEquivalent: "c")
        e.addItem(withTitle: "Select All", action: #selector(NSText.selectAll(_:)), keyEquivalent: "a")
        w.addItem(withTitle: "Close", action: #selector(NSWindow.performClose(_:)), keyEquivalent: "w")
        w.addItem(withTitle: "Minimize", action: #selector(NSWindow.performMiniaturize(_:)), keyEquivalent: "m")
        for (item, menu) in [(app, a), (edit, e), (win, w)] { item.submenu = menu; bar.addItem(item) }
        NSApp.mainMenu = bar
    }

    private func button(_ title: String, _ action: Selector, main: Bool = false) -> NSButton {
        let b = NSButton(title: title, target: self, action: action)
        b.bezelStyle = .rounded
        b.controlSize = .large
        if main {
            b.bezelColor = .signal
            b.keyEquivalent = "\r"
        }
        return b
    }

    private func link(_ title: String, _ action: Selector, _ colour: NSColor) -> NSButton {
        let b = NSButton(title: title, target: self, action: action)
        b.isBordered = false
        b.attributedTitle = NSAttributedString(string: title, attributes: [.foregroundColor: colour, .underlineStyle: NSUnderlineStyle.single.rawValue, .font: NSFont.systemFont(ofSize: 13)])
        b.setButtonType(.momentaryChange)
        b.addCursorRect(b.bounds, cursor: .pointingHand)
        return b
    }

    private func row(_ views: [NSView], spacing: CGFloat = 8) -> NSStackView {
        let r = NSStackView(views: views)
        r.orientation = .horizontal
        r.spacing = spacing
        r.alignment = .centerY
        return r
    }

    private func makeWindow() {
        window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 700, height: 580), styleMask: [.titled, .closable, .miniaturizable, .resizable], backing: .buffered, defer: false)
        window.title = "Project OWN Desktop"
        window.isReleasedWhenClosed = false
        window.minSize = NSSize(width: 620, height: 500)
        window.backgroundColor = .paper
        window.delegate = self
        window.center()
        window.setFrameAutosaveName("main")

        let title = NSTextField(labelWithString: "Project OWN Desktop")
        title.font = .systemFont(ofSize: 24, weight: .semibold)
        title.textColor = .ink
        let sub = NSTextField(wrappingLabelWithString: "Open Web Node, on this Mac: build sites with the same stack as your server, or host them from here.")
        sub.textColor = .muted
        status.font = .systemFont(ofSize: 14, weight: .semibold)
        status.textColor = .ink
        dot.font = .systemFont(ofSize: 14)
        hint.textColor = .muted
        hint.isSelectable = true

        setup = button("Set up", #selector(doSetup), main: true)
        open = button("Open panel", #selector(doOpen), main: true)
        start = button("Start", #selector(doStart))
        folder = button("Sites folder", #selector(doFolder))
        terminal = button("Terminal", #selector(doTerminal))

        atLogin = NSButton(checkboxWithTitle: "Open at login", target: self, action: #selector(doAtLogin))
        atLogin.state = AtLogin.on ? .on : .off
        awake = NSButton(checkboxWithTitle: "Keep this Mac awake while it runs", target: self, action: #selector(doAwake))
        awake.state = Settings.now.keepAwake ? .on : .off
        memory = NSPopUpButton()
        memory.addItem(withTitle: "Automatic (\(Settings.automaticMB / 1024) GB)")
        for gb in [1, 2, 3, 4, 6, 8, 12, 16] where UInt64(gb) << 30 <= ProcessInfo.processInfo.physicalMemory * 3 / 4 {
            memory.addItem(withTitle: "\(gb) GB")
            memory.lastItem?.tag = gb * 1024
        }
        memory.selectItem(withTag: Settings.now.memoryMB)
        memory.target = self
        memory.action = #selector(doMemory)
        memory.setAccessibilityLabel("Memory it may use")
        theme = NSPopUpButton()
        for (name, value) in [("Automatic", ""), ("Light", "light"), ("Dark", "dark")] {
            theme.addItem(withTitle: name)
            theme.lastItem?.representedObject = value
        }
        theme.selectItem(at: max(0, theme.indexOfItem(withRepresentedObject: Settings.now.theme)))
        theme.target = self
        theme.action = #selector(doTheme)
        theme.setAccessibilityLabel("Theme")
        let memoryLabel = NSTextField(labelWithString: "Memory"), themeLabel = NSTextField(labelWithString: "Theme")
        for l in [memoryLabel, themeLabel] { l.textColor = .ink }

        log.isEditable = false
        log.isRichText = false
        log.font = .monospacedSystemFont(ofSize: 11.5, weight: .regular)
        log.backgroundColor = NSColor(srgbRed: 16 / 255, green: 15 / 255, blue: 11 / 255, alpha: 1)
        log.textColor = NSColor(srgbRed: 236 / 255, green: 232 / 255, blue: 221 / 255, alpha: 1)
        log.textContainerInset = NSSize(width: 10, height: 10)
        log.autoresizingMask = [.width]
        log.isVerticallyResizable = true
        log.textContainer?.widthTracksTextView = true
        log.setAccessibilityLabel("What it's doing")
        let scroll = NSScrollView()
        scroll.documentView = log
        scroll.hasVerticalScroller = true
        scroll.scrollerStyle = .overlay
        scroll.appearance = NSAppearance(named: .darkAqua) // it's dark in both looks
        scroll.drawsBackground = true
        scroll.backgroundColor = log.backgroundColor
        scroll.borderType = .noBorder
        scroll.wantsLayer = true
        scroll.layer?.cornerRadius = 8

        let head = row([title, themeLabel, theme])
        head.distribution = .fill
        head.setCustomSpacing(6, after: themeLabel)
        title.setContentHuggingPriority(.init(1), for: .horizontal) // it takes the room, so the theme sits at the right
        let page = NSStackView(views: [head, sub, row([dot, status], spacing: 6), hint, row([setup, open, start, folder, terminal]),
                                       row([atLogin, awake, row([memoryLabel, memory], spacing: 6)], spacing: 18),
                                       row([link("Host sites from this Mac…", #selector(doHosting), .signalText), link("Remove from this Mac…", #selector(doRemove), .muted)], spacing: 18),
                                       scroll, link("Help and source: github.com/zaimzamzuri/project-own", #selector(doHelp), .signalText)])
        page.orientation = .vertical
        page.alignment = .leading
        page.spacing = 12
        page.setCustomSpacing(4, after: head)
        page.setCustomSpacing(18, after: sub)
        page.setCustomSpacing(4, after: page.views[2])
        page.edgeInsets = NSEdgeInsets(top: 18, left: 22, bottom: 16, right: 22)
        page.translatesAutoresizingMaskIntoConstraints = false
        let content = window.contentView!
        content.addSubview(page)
        NSLayoutConstraint.activate([
            page.topAnchor.constraint(equalTo: content.topAnchor), page.bottomAnchor.constraint(equalTo: content.bottomAnchor),
            page.leadingAnchor.constraint(equalTo: content.leadingAnchor), page.trailingAnchor.constraint(equalTo: content.trailingAnchor),
            head.widthAnchor.constraint(equalTo: page.widthAnchor, constant: -44),
            scroll.widthAnchor.constraint(equalTo: page.widthAnchor, constant: -44), scroll.heightAnchor.constraint(greaterThanOrEqualToConstant: 140),
            sub.widthAnchor.constraint(lessThanOrEqualTo: page.widthAnchor, constant: -44), hint.widthAnchor.constraint(lessThanOrEqualTo: page.widthAnchor, constant: -44),
        ])
        scroll.setContentHuggingPriority(.init(1), for: .vertical)
    }

    private func makeTray() {
        tray = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
        tray.button?.image = Mark.menuBar()
        tray.button?.setAccessibilityLabel("Project OWN Desktop")
        let m = NSMenu()
        m.addItem(withTitle: "Open panel", action: #selector(doOpen), keyEquivalent: "").target = self
        trayStart = m.addItem(withTitle: "Start", action: #selector(doStart), keyEquivalent: "")
        trayStart.target = self
        m.addItem(withTitle: "Sites folder", action: #selector(doFolder), keyEquivalent: "").target = self
        m.addItem(withTitle: "Show window", action: #selector(show), keyEquivalent: "").target = self
        m.addItem(.separator())
        m.addItem(withTitle: "Quit (stops Project OWN)", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "")
        tray.menu = m
    }

    @objc private func show() {
        window.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
    }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows: Bool) -> Bool { show(); return true }

    // Closing the window leaves Project OWN running; Quit stops it.
    func windowShouldClose(_ sender: NSWindow) -> Bool {
        guard Linux.shared.isRunning else { NSApp.terminate(nil); return false }
        if !told { told = true; say("Project OWN keeps running. Its icon is in the menu bar; Quit there stops it.") }
        return true
    }

    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        guard Linux.shared.isRunning else { return .terminateNow }
        say("Stopping Project OWN…")
        DispatchQueue.global().async {
            Linux.shared.stop()
            DispatchQueue.main.async { NSApp.reply(toApplicationShouldTerminate: true) }
        }
        return .terminateLater
    }

    // ---- how it's doing

    private func tick() {
        testCommand()
        guard !busy else { return }
        refresh()
    }

    private func refresh() {
        let running = Linux.shared.isRunning, ready = Files.has(Files.ready)
        if running {
            DispatchQueue.global().async {
                let now = App.panelAnswers()
                if now && ready { self.showSites() }
                DispatchQueue.main.async { self.up = now; self.paint(running: Linux.shared.isRunning, ready: Files.has(Files.ready)) }
            }
        } else { up = false }
        paint(running: running, ready: ready)
    }

    private func paint(running: Bool, ready: Bool) {
        setup.isHidden = ready
        open.isHidden = !ready
        setup.isEnabled = !busy
        open.isEnabled = !busy
        start.isEnabled = ready && !busy
        folder.isEnabled = ready && !busy
        terminal.isEnabled = ready && running
        start.title = running ? "Stop" : "Start"
        trayStart.title = start.title
        let (colour, text, more): (NSColor, String, String)
        if !ready {
            (colour, text, more) = (.muted, busy ? "Setting up…" : "Not set up yet", "Set up downloads Debian Linux and installs Project OWN in it, on this Mac. It takes a few minutes.")
        } else if running && up {
            (colour, text, more) = (.good, "Running", "Panel at http://localhost:\(panelPort) · sites at http://NAME.localhost · files in “\(Sites.folder.lastPathComponent)”, in your home folder")
        } else if running {
            (colour, text, more) = (.signalText, "Starting…", "Waiting for the panel to answer.")
        } else {
            (colour, text, more) = (.muted, "Stopped", "Start it to work on your sites. It uses memory only while running.")
        }
        dot.textColor = colour
        status.stringValue = text
        hint.stringValue = more
        tray.button?.toolTip = "Project OWN Desktop: " + text
        // While it runs: no App Nap, and no sleep if you asked for that.
        if running && activity == nil {
            activity = ProcessInfo.processInfo.beginActivity(options: .userInitiatedAllowingIdleSystemSleep, reason: "Project OWN is running")
        } else if !running, let a = activity { ProcessInfo.processInfo.endActivity(a); activity = nil }
        let stay = running && Settings.now.keepAwake
        if stay && noSleep == nil {
            noSleep = ProcessInfo.processInfo.beginActivity(options: .idleSystemSleepDisabled, reason: "Project OWN is hosting sites")
        } else if !stay, let a = noSleep { ProcessInfo.processInfo.endActivity(a); noSleep = nil }
    }

    // showSites mounts the sites' folder once there's a site: it looks often
    // just after a start, then every 15 seconds until there is one.
    private func showSites() {
        siteLock.lock()
        let due = Date().timeIntervalSince(lastLook) > (Date().timeIntervalSince(Linux.shared.since) < 120 ? 2 : 15)
        if due { lastLook = Date() }
        siteLock.unlock()
        if due && !Sites.isMounted { try? Sites.mount() }
    }

    static func panelAnswers() -> Bool {
        var ok = false
        let done = DispatchSemaphore(value: 0)
        var r = URLRequest(url: URL(string: "http://localhost:\(panelPort)/api/setup/status")!, cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: 4)
        r.setValue("Project OWN Desktop", forHTTPHeaderField: "User-Agent")
        let t = URLSession.shared.dataTask(with: r) { _, resp, _ in ok = (resp as? HTTPURLResponse) != nil; done.signal() }
        t.resume()
        _ = done.wait(timeout: .now() + 5)
        return ok
    }

    func say(_ line: String) {
        DispatchQueue.main.async {
            if let h = try? FileHandle(forWritingTo: Files.at("app.log")) {
                _ = try? h.seekToEnd()
                try? h.write(contentsOf: Data((line + "\n").utf8))
                try? h.close()
            } else { try? (line + "\n").write(to: Files.at("app.log"), atomically: false, encoding: .utf8) }
            guard let s = self.log.textStorage else { return }
            if s.length > 200_000 { s.deleteCharacters(in: NSRange(location: 0, length: 100_000)) }
            let text = (s.length > 0 ? "\n" : "") + line
            s.append(NSAttributedString(string: text, attributes: [.font: self.log.font!, .foregroundColor: self.log.textColor!]))
            self.log.scrollToEndOfDocument(nil)
        }
    }

    // ---- what the buttons do (each off the main thread, one at a time)

    private func run(_ f: @escaping () throws -> Void) {
        guard !busy else { return }
        busy = true
        refresh()
        work.async {
            do { try f() } catch { self.say(error.localizedDescription) }
            DispatchQueue.main.async { self.busy = false; self.refresh() }
        }
    }

    @objc private func doSetup() { run { try self.setUp() } }
    @objc private func doOpen() { run { try self.openPanel() } }
    @objc private func doStart() {
        if Linux.shared.isRunning { run { Linux.shared.stop(); self.say("Stopped. Your sites and data stay where they are.") } } else { run { try self.startAndWait() } }
    }

    private func setUp() throws {
        warnAboutPorts()
        try Linux.shared.make(say)
        say("Starting Debian for the first time…")
        try Linux.shared.start()
        guard Linux.shared.answers(within: 300) else { throw Trouble("Debian didn't answer. What it wrote is in \(Files.at("console.log").path). Set up tries again.") }
        say("Installing Project OWN (the same installer as on a server, in desktop mode)…")
        // For developers: OWN_DESKTOP_BINARY and OWN_DESKTOP_INSTALLER (files
        // on this Mac) install a local build instead of the release.
        var install = "curl -fsSL \(installURL) | bash -s -- --desktop=mac\n"
        if let bin = env["OWN_DESKTOP_BINARY"], let sh = env["OWN_DESKTOP_INSTALLER"] {
            for (from, to) in [(bin, "/root/own-local"), (sh, "/root/own-install.sh")] {
                Tool.run("/usr/bin/scp", ["-q", "-F", Files.at(Files.sshConfig).path, from, "own-desktop:" + to], onLine: say)
            }
            install = "bash /root/own-install.sh --desktop=mac --binary=/root/own-local\n"
        }
        let code = Linux.shared.shell("""
        set -e
        export DEBIAN_FRONTEND=noninteractive
        cloud-init status --wait >/dev/null || true
        # A download server that crawls would hold everything up: leave it
        # after a while, and ask again (it's often another one that answers).
        for limit in 40 90 1800; do
          timeout $limit apt-get update -q >/dev/null 2>&1 && break
          [ $limit != 1800 ] || { echo "Couldn't fetch Debian's package lists. Check this Mac's internet connection."; exit 1; }
          echo "  Debian's download server is slow from here; trying again…"
        done
        apt-get install -y -q curl ca-certificates >/dev/null
        \(install)
        """, onLine: say)
        guard code == 0 else { throw Trouble("The install stopped. The lines above say why; Set up tries again from where it stopped.") }
        say("Sharing the sites' folder with this Mac…")
        let shared = Linux.shared.shell("""
        set -e
        export DEBIAN_FRONTEND=noninteractive
        apt-get install -y -q --no-install-recommends nfs-kernel-server >/dev/null
        systemctl disable --now rpcbind.socket rpcbind.service >/dev/null 2>&1 || true
        systemctl mask rpcbind.socket rpcbind.service >/dev/null 2>&1 || true
        mkdir -p /etc/exports.d
        systemctl enable own-desktop-share.service own-desktop-share.path >/dev/null 2>&1
        systemctl restart nfs-server
        systemctl start own-desktop-share.path
        /usr/local/sbin/own-desktop-share
        """, onLine: say)
        if shared != 0 { say("  That didn't work, so Sites folder won't open in Finder; everything else does.") }
        // Its first start is done: from here on it's an ordinary Debian.
        Linux.shared.shell("touch /etc/cloud/cloud-init.disabled; rm -f /root/own-local /root/own-install.sh")
        try ISO8601DateFormatter().string(from: Date()).write(to: Files.at(Files.ready), atomically: true, encoding: .utf8)
        try? FileManager.default.removeItem(at: Files.at(Files.seed))
        say("Project OWN is ready. Opening the panel…")
        try openPanel()
    }

    private func startAndWait() throws {
        if Linux.shared.isRunning && App.panelAnswers() { return }
        warnAboutPorts()
        say("Starting Project OWN…")
        try Linux.shared.start()
        for _ in 0..<90 where !App.panelAnswers() { usleep(700_000) }
        say(App.panelAnswers() ? "Running. Panel at http://localhost:\(panelPort); sites at http://NAME.localhost." : "The panel didn't answer yet; it may still be starting.")
    }

    // openPanel signs you in with a one-time link: the panel only answers
    // this Mac, and whoever can run this is root in it already.
    private func openPanel() throws {
        try startAndWait()
        // The owner is named after your Mac account the first time.
        let name = NSUserName().lowercased().filter { ("a"..."z").contains($0) || ("0"..."9").contains($0) }
        var lines: [String] = []
        Linux.shared.shell("own desktop-link \(name.count >= 3 ? name : "owner")") { lines.append($0) }
        for l in lines.map({ $0.trimmingCharacters(in: .whitespaces) }) where l.hasPrefix("http://localhost:") {
            guard let url = URL(string: l) else { break }
            // For automated tests: write the link down instead of opening a browser.
            if env["OWN_DESKTOP_NO_BROWSER"] == "1" { say("Sign-in link: " + l) } else { DispatchQueue.main.async { NSWorkspace.shared.open(url) } }
            return
        }
        throw Trouble("The panel didn't give a sign-in link:\n  " + lines.joined(separator: "\n  "))
    }

    // Another web server on this Mac may have port 80 or 443 already.
    private func warnAboutPorts() {
        guard !Linux.shared.isRunning else { return }
        for port in [80, 443, Int(panelPort)] {
            let r = Tool.output("/usr/sbin/lsof", ["-nP", "-iTCP:\(port)", "-sTCP:LISTEN", "-Fc"])
            guard let who = r.lines.first(where: { $0.hasPrefix("c") })?.dropFirst(), who != "OwnDesktop" else { continue }
            say("Note: \(who) on this Mac uses port \(port). Stop it, or " + (port == Int(panelPort) ? "the panel won't open." : "sites won't open at http\(port == 443 ? "s" : "")://NAME.localhost. The panel still works."))
        }
    }

    @objc private func doFolder() {
        run {
            try self.startAndWait()
            if !Sites.isMounted {
                guard Linux.shared.shell("/usr/local/sbin/own-desktop-share; test -s /etc/exports.d/own-desktop.exports && grep -q /srv /etc/exports.d/own-desktop.exports") == 0 else {
                    self.say("No sites yet. Add one in the panel, and its files show up here.")
                    return
                }
                try Sites.mount()
            }
            self.say("Your sites' files are in \(Sites.folder.path), while Project OWN runs.")
            if env["OWN_DESKTOP_NO_BROWSER"] != "1" { DispatchQueue.main.async { NSWorkspace.shared.open(Sites.folder) } }
        }
    }

    @objc private func doTerminal() {
        let f = Files.at("Terminal.command")
        let text = "#!/bin/sh\n# Opened by Project OWN Desktop: a shell in its Linux system, where the sites are.\nclear\nexec /usr/bin/ssh -t -F '\(Files.at(Files.sshConfig).path)' own-desktop 'cd /srv/own/sites && exec bash -l'\n"
        do {
            try text.write(to: f, atomically: true, encoding: .utf8)
            try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: f.path)
            NSWorkspace.shared.open(f)
        } catch { say("Couldn't open a terminal: \(error.localizedDescription)") }
    }

    @objc private func doAtLogin() {
        do { try AtLogin.set(atLogin.state == .on) } catch { say("Couldn't change that: \(error.localizedDescription)") }
        atLogin.state = AtLogin.on ? .on : .off
    }

    @objc private func doAwake() { Settings.change { $0.keepAwake = awake.state == .on }; refresh() }

    @objc private func doMemory() {
        Settings.change { $0.memoryMB = memory.selectedTag() }
        say("Memory: \(Settings.now.memoryInUse / 1024) GB" + (Linux.shared.isRunning ? ", from the next start (Stop, then Start)." : "."))
    }

    @objc private func doTheme() {
        Settings.change { $0.theme = theme.selectedItem?.representedObject as? String ?? "" }
        wear()
    }

    // wear puts on the chosen look, or the Mac's own.
    private func wear() {
        let looks: [String: NSAppearance.Name] = ["light": .aqua, "dark": .darkAqua]
        NSApp.appearance = looks[Settings.now.theme].flatMap { NSAppearance(named: $0) }
    }

    @objc private func doHelp() { NSWorkspace.shared.open(URL(string: helpURL)!) }

    @objc private func doHosting() {
        ask("Host sites from this Mac", """
        This Mac can host your sites for the whole internet, as it is, with no router settings.

        1. Tick Open at login and Keep this Mac awake while it runs, and keep it plugged in.

        2. In the panel, add each site with its own domain.

        3. On the panel's Remote access page, install Cloudflare Tunnel and connect it (your domain's DNS at Cloudflare, a free account). Visitors reach your sites through Cloudflare, which gives them a certificate; this Mac opens the connection itself, so nothing is opened on your router.

        The panel stays on this Mac only: nobody on the internet can reach it.

        Good to know: a MacBook still sleeps when you close its lid, unless a screen is connected. A Mac mini or iMac doesn't have that problem.
        """, ["OK"])
    }

    @discardableResult
    private func ask(_ title: String, _ text: String, _ buttons: [String], danger: Bool = false) -> Bool {
        let a = NSAlert()
        a.messageText = title
        a.informativeText = text
        if danger { a.alertStyle = .critical }
        buttons.forEach { a.addButton(withTitle: $0) }
        if danger {
            a.buttons.first?.hasDestructiveAction = true
            a.buttons.first?.keyEquivalent = ""
            a.buttons.last?.keyEquivalent = "\u{1b}"
        }
        return a.runModal() == .alertFirstButtonReturn
    }

    @objc private func doRemove() {
        guard !busy else { return }
        guard ask("Remove Project OWN from this Mac?", "This deletes its Linux system with every site, database and file in it. It can't be undone.", ["Continue", "Cancel"], danger: true),
              ask("Really delete every site and database in Project OWN Desktop?", "There's no way to get them back afterwards, unless you have a backup elsewhere.", ["Delete everything", "Cancel"], danger: true) else { return }
        removeNow()
    }

    private func removeNow() {
        run {
            Linux.shared.remove()
            try? AtLogin.set(false)
            DispatchQueue.main.async { self.atLogin.state = .off }
            self.say("Removed. Set up starts again from scratch; to remove the app too, drag it to the Trash.")
        }
    }

    // ---- automated tests

    // With OWN_DESKTOP_TEST=1, a line written to the file "do" in the app's
    // folder does what a button does, and "shot FILE" saves the window's
    // picture.
    private func testCommand() {
        guard env["OWN_DESKTOP_TEST"] == "1", let line = try? String(contentsOf: Files.at("do"), encoding: .utf8) else { return }
        try? FileManager.default.removeItem(at: Files.at("do"))
        let w = line.trimmingCharacters(in: .whitespacesAndNewlines).split(separator: " ", maxSplits: 1).map(String.init)
        switch w.first {
        case "setup": doSetup()
        case "open": doOpen()
        case "start", "stop": doStart()
        case "folder": doFolder()
        case "terminal": doTerminal()
        case "remove": removeNow()
        case "quit": NSApp.terminate(nil)
        case "login": atLogin.performClick(nil)
        case "awake": awake.performClick(nil)
        case "memory": memory.selectItem(withTag: (Int(w.last ?? "") ?? 0) * 1024); doMemory()
        case "show": show()
        case "theme": theme.selectItem(withTitle: w.last ?? ""); doTheme()
        case "shot":
            guard w.count == 2, let v = window.contentView?.superview, let rep = v.bitmapImageRepForCachingDisplay(in: v.bounds) else { return }
            v.cacheDisplay(in: v.bounds, to: rep)
            try? rep.representation(using: .png, properties: [:])?.write(to: URL(fileURLWithPath: w[1]))
        default: break
        }
    }
}

// ------------------------------------------------------------------ open at login

enum AtLogin {
    private static let label = "my.zaimzamzuri.own-desktop"
    private static let file = FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent("Library/LaunchAgents/\(label).plist")

    static var on: Bool { FileManager.default.fileExists(atPath: file.path) }

    static func set(_ on: Bool) throws {
        guard on else { if self.on { try FileManager.default.removeItem(at: file) }; return }
        let d: [String: Any] = ["Label": label, "ProgramArguments": [Bundle.main.executablePath ?? "", "--hidden"], "RunAtLoad": true, "ProcessType": "Interactive"]
        try FileManager.default.createDirectory(at: file.deletingLastPathComponent(), withIntermediateDirectories: true)
        try PropertyListSerialization.data(fromPropertyList: d, format: .xml, options: 0).write(to: file, options: .atomic)
    }
}

// ------------------------------------------------------------------ the icon

// The Project OWN mark: an ink square, a signal-red ring open towards the
// top-right corner, and a wireframe globe leaving it (the same shapes as
// icon.svg and the Windows app's), drawn at any size.
enum Mark {
    private static func shapes(ring: NSColor, globe: NSColor) {
        let r = NSBezierPath()
        r.appendArc(withCenter: NSPoint(x: 16, y: 16), radius: 8, startAngle: -3, endAngle: 273, clockwise: false)
        r.lineWidth = 3.8
        r.lineCapStyle = .round
        ring.setStroke()
        r.stroke()
        globe.setStroke()
        let o = NSBezierPath(ovalIn: NSRect(x: 23.07 - 3.3, y: 8.93 - 3.3, width: 6.6, height: 6.6))
        o.lineWidth = 0.8
        o.stroke()
        let m = NSBezierPath(ovalIn: NSRect(x: 23.07 - 1.4, y: 8.93 - 3.3, width: 2.8, height: 6.6))
        for (x1, x2, y) in [(19.77, 26.37, 8.93), (20.24, 25.9, 7.23), (20.24, 25.9, 10.63)] {
            m.move(to: NSPoint(x: x1, y: y))
            m.line(to: NSPoint(x: x2, y: y))
        }
        m.lineWidth = 0.5
        m.lineCapStyle = .round
        m.stroke()
    }

    // The app's icon, on the shape and margins macOS gives icons.
    static func png(_ px: Int) -> Data? {
        guard let rep = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: px, pixelsHigh: px, bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false,
                                         colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0), let ctx = NSGraphicsContext(bitmapImageRep: rep) else { return nil }
        NSGraphicsContext.saveGraphicsState()
        defer { NSGraphicsContext.restoreGraphicsState() }
        NSGraphicsContext.current = ctx
        let k = CGFloat(px) / 1024, t = NSAffineTransform()
        t.translateX(by: 0, yBy: CGFloat(px))
        t.scaleX(by: k, yBy: -k) // y goes down, as in the other versions
        t.concat()
        NSColor(srgbRed: 22 / 255, green: 21 / 255, blue: 15 / 255, alpha: 1).setFill()
        NSBezierPath(roundedRect: NSRect(x: 100, y: 100, width: 824, height: 824), xRadius: 186, yRadius: 186).fill()
        let s = NSAffineTransform()
        s.translateX(by: 100, yBy: 100)
        s.scale(by: 824 / 32)
        s.concat()
        shapes(ring: NSColor(srgbRed: 226 / 255, green: 73 / 255, blue: 47 / 255, alpha: 1), globe: NSColor(srgbRed: 242 / 255, green: 239 / 255, blue: 231 / 255, alpha: 1))
        ctx.flushGraphics()
        return rep.representation(using: .png, properties: [:])
    }

    static func menuBar() -> NSImage {
        let i = NSImage(size: NSSize(width: 18, height: 18), flipped: true) { _ in
            let t = NSAffineTransform()
            t.scale(by: 18 / 23)
            t.translateX(by: -5.5, yBy: -4)
            t.concat()
            shapes(ring: .black, globe: .black)
            return true
        }
        i.isTemplate = true
        return i
    }

    // The pictures iconutil makes an .icns from.
    static func writeSet(_ dir: String) {
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        for s in [16, 32, 128, 256, 512] {
            try? png(s)?.write(to: URL(fileURLWithPath: "\(dir)/icon_\(s)x\(s).png"))
            try? png(s * 2)?.write(to: URL(fileURLWithPath: "\(dir)/icon_\(s)x\(s)@2x.png"))
        }
    }
}

// ------------------------------------------------------------------ start

if CommandLine.arguments.count == 3 && CommandLine.arguments[1] == "--make-icon" {
    Mark.writeSet(CommandLine.arguments[2])
    exit(0)
}
signal(SIGPIPE, SIG_IGN)
// One copy at a time, as they'd use the same disk: a second one brings up the
// window of the first, and leaves.
let one = open(Files.at("lock").path, O_CREAT | O_RDWR | O_CLOEXEC, 0o600)
if one >= 0 && flock(one, LOCK_EX | LOCK_NB) != 0 {
    let first = NSRunningApplication.runningApplications(withBundleIdentifier: Bundle.main.bundleIdentifier ?? "").first { $0.processIdentifier != getpid() }
    if let at = first?.bundleURL, !CommandLine.arguments.contains("--hidden") { NSWorkspace.shared.open(at) }
    exit(0)
}
// Asked to close by another program, such as the one-line installer when it
// updates the app: the same as Quit, so Linux shuts down properly. It's
// handed to the run loop, because closing waits for work on the main queue.
signal(SIGTERM, SIG_IGN)
let asked = DispatchSource.makeSignalSource(signal: SIGTERM, queue: .main)
asked.setEventHandler { NSApp.performSelector(onMainThread: #selector(NSApplication.terminate(_:)), with: nil, waitUntilDone: false) }
asked.resume()
var files = rlimit(rlim_cur: 8192, rlim_max: 8192)
setrlimit(RLIMIT_NOFILE, &files)
let delegate = App()
NSApplication.shared.delegate = delegate
NSApplication.shared.setActivationPolicy(.regular)
NSApplication.shared.run()
