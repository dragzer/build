//! Windows process discovery and association for the dev services.
//!
//! The GUI can be restarted while services are still alive (or services may be
//! launched by air / pnpm rather than directly by the GUI), so status and stop
//! actions must be tied to the actual OS process tree rather than only to the
//! `Child` handles held by the current GUI instance.

use crate::orchestrate::make_cmd;
use std::collections::{HashMap, HashSet};
use std::path::{Path, PathBuf};

#[derive(Clone, Debug)]
pub(crate) struct ProcInfo {
    pub pid: u32,
    pub parent: u32,
    pub name: String,
    pub cmd: String,
}

/// Ports used by the three individually toggleable services, used to discover
/// the actual OS process owning each service console.
pub(crate) const SERVICE_PORTS: [(&str, u16); 3] =
    [("admin-api", 5280), ("jobs-runner", 5890), ("vite", 5279)];

pub(crate) fn service_port(name: &str) -> Option<u16> {
    SERVICE_PORTS
        .iter()
        .find(|(n, _)| *n == name)
        .map(|(_, port)| *port)
}

/// Snapshot of PID / PPID / image name / command line via Win32_Process.
#[cfg(windows)]
pub(crate) fn snapshot() -> Vec<ProcInfo> {
    const PS: &str = r#"[Console]::OutputEncoding = [System.Text.Encoding]::UTF8; Get-CimInstance Win32_Process | ForEach-Object { $c = $_.CommandLine -replace "[\r\n|]", " "; "{0}|{1}|{2}|{3}" -f $_.ProcessId, $_.ParentProcessId, $_.Name, $c }"#;
    let args = vec![
        "-NoProfile".into(),
        "-NonInteractive".into(),
        "-Command".into(),
        PS.into(),
    ];
    let Ok(out) = make_cmd("powershell.exe", &args, Path::new("."), &[]).output() else {
        return Vec::new();
    };
    let text = String::from_utf8_lossy(&out.stdout);
    text.lines()
        .filter_map(|line| {
            let mut parts = line.splitn(4, '|');
            let pid = parts.next()?.trim().parse::<u32>().ok()?;
            let parent = parts.next()?.trim().parse::<u32>().ok()?;
            let name = parts.next()?.trim().to_string();
            let cmd = parts.next().unwrap_or("").trim().to_string();
            Some(ProcInfo {
                pid,
                parent,
                name,
                cmd,
            })
        })
        .collect()
}

#[cfg(not(windows))]
pub(crate) fn snapshot() -> Vec<ProcInfo> {
    Vec::new()
}

/// Whether a process in `snap` belongs to `name`'s dev service tree.
fn matches(name: &str, p: &ProcInfo) -> bool {
    let cmd = p.cmd.to_ascii_lowercase();
    let exe = p.name.to_ascii_lowercase();
    match name {
        "admin-api" => {
            cmd.contains("admin-api.toml")
                || (exe == "admin-api.exe" && cmd.contains(".air-admin-api"))
        }
        "jobs-runner" => {
            cmd.contains("jobs-runner.toml")
                || (exe == "jobs-runner.exe" && cmd.contains(".air-jobs-runner"))
        }
        "vite" => {
            exe == "node.exe"
                && cmd.contains("vite")
                && (cmd.contains("\\system\\admin\\") || cmd.contains(".dev-staging"))
        }
        "file-sync" | "devsync" => {
            (exe == "file-sync.exe" || exe == "devsync.exe") && cmd.contains("-staging")
        }
        _ => false,
    }
}

/// Extract distinct PIDs LISTENING on `port` from `netstat -ano` output.
/// The local address column is matched on the exact port so `:5280` never
/// matches `:52801`, and IPv4/IPv6 wildcard bindings both work.
pub(crate) fn parse_listening_pids(text: &str, port: u16) -> Vec<u32> {
    let port_str = port.to_string();
    let mut pids = Vec::new();
    for line in text.lines() {
        let fields: Vec<&str> = line.split_whitespace().collect();
        if fields.len() < 5 || !fields[3].eq_ignore_ascii_case("LISTENING") {
            continue;
        }
        let listens = fields[1]
            .rsplit_once(':')
            .is_some_and(|(_, p)| p == port_str);
        if !listens {
            continue;
        }
        if let Ok(pid) = fields[4].parse::<u32>() {
            if pid != std::process::id() && !pids.contains(&pid) {
                pids.push(pid);
            }
        }
    }
    pids.sort_unstable();
    pids
}

/// PIDs listening on `port` (TCP, LISTENING), ordered ascending.
pub(crate) fn port_listening_pids(port: u16) -> Vec<u32> {
    let Ok(out) = make_cmd("netstat", &["-ano".into()], Path::new("."), &[]).output() else {
        return Vec::new();
    };
    parse_listening_pids(&String::from_utf8_lossy(&out.stdout), port)
}

/// First PID listening on `port`, used as a fallback root for vite.
fn port_pid(port: u16) -> Option<u32> {
    port_listening_pids(port).first().copied()
}

/// Image name for a PID from a process snapshot.
pub(crate) fn process_name(snap: &[ProcInfo], pid: u32) -> Option<String> {
    snap.iter().find(|p| p.pid == pid).map(|p| p.name.clone())
}

/// All PIDs belonging to `name`: matched roots, their descendants and the
/// ancestor chain up to (but excluding) any dev-gui.exe / explorer.exe.
pub(crate) fn service_pids(snap: &[ProcInfo], name: &str) -> Vec<u32> {
    let fallback = if name == "vite" {
        service_port(name).and_then(port_pid)
    } else {
        None
    };
    service_pids_with_port(snap, name, fallback)
}

fn service_pids_with_port(
    snap: &[ProcInfo],
    name: &str,
    fallback_port_pid: Option<u32>,
) -> Vec<u32> {
    let mut roots: Vec<u32> = snap
        .iter()
        .filter(|p| matches(name, p))
        .map(|p| p.pid)
        .collect();
    if let Some(pid) = fallback_port_pid {
        roots.push(pid);
    }
    if roots.is_empty() {
        return Vec::new();
    }

    let by_pid: HashMap<u32, &ProcInfo> = snap.iter().map(|p| (p.pid, p)).collect();
    let mut tree = HashSet::new();
    let mut stack = roots.clone();
    while let Some(pid) = stack.pop() {
        if !tree.insert(pid) {
            continue;
        }
        for p in snap {
            if p.parent == pid && !tree.contains(&p.pid) {
                stack.push(p.pid);
            }
        }
    }
    for root in roots {
        let mut cur = root;
        for _ in 0..32 {
            let Some(p) = by_pid.get(&cur) else { break };
            let Some(pp) = by_pid.get(&p.parent) else {
                break;
            };
            let parent_name = pp.name.to_ascii_lowercase();
            if parent_name == "dev-gui.exe" || parent_name == "explorer.exe" || p.parent == cur {
                break;
            }
            if !tree.insert(p.parent) {
                break;
            }
            cur = p.parent;
        }
    }

    let gui_pids: HashSet<u32> = snap
        .iter()
        .filter(|p| p.name.eq_ignore_ascii_case("dev-gui.exe"))
        .map(|p| p.pid)
        .collect();
    tree.retain(|pid| !gui_pids.contains(pid) && *pid != std::process::id());
    let mut out: Vec<u32> = tree.into_iter().collect();
    out.sort_unstable();
    out
}

/// Infer the stack root (staging dir or `system` checkout) from a running
/// air-built Go binary, so single-service restarts after a GUI restart reuse
/// the same staging tree.
pub(crate) fn service_stack(snap: &[ProcInfo]) -> Option<PathBuf> {
    for p in snap {
        let lower = p.cmd.to_ascii_lowercase();
        for marker in ["\\server\\.air-admin-api\\", "\\server\\.air-jobs-runner\\"] {
            if let Some(idx) = lower.find(marker) {
                let prefix = p.cmd[..idx].trim();
                let root = prefix
                    .rsplit(|c: char| c == '"' || c == ' ' || c == '\t')
                    .find(|s| s.contains(':') && s.len() > 3)
                    .unwrap_or(prefix);
                if !root.is_empty() {
                    return Some(PathBuf::from(root));
                }
            }
        }
    }
    None
}

/// Infer the resolved `air` executable from a running air process.
pub(crate) fn air_exe(snap: &[ProcInfo]) -> Option<String> {
    for p in snap {
        if p.name.eq_ignore_ascii_case("air.exe") && p.cmd.to_ascii_lowercase().contains(".toml") {
            let exe = p.cmd.trim_start_matches('"');
            let exe = if p.cmd.starts_with('"') {
                exe.split('"').next().unwrap_or("")
            } else {
                exe.split(" -c ").next().unwrap_or("")
            };
            if !exe.is_empty() {
                return Some(exe.to_string());
            }
        }
    }
    None
}

/// Terminate processes whose image name matches `image` and whose command line
/// contains `root`, so one workspace's dev tools never kill another workspace's
/// air / admin-api / jobs-runner processes.
pub(crate) fn kill_scoped_image(image: &str, root: &Path, env: &[(&str, String)]) -> bool {
    let needle = root
        .display()
        .to_string()
        .to_lowercase()
        .replace('\'', "''");
    let exe = image.replace('\'', "''");
    let ps = format!(
        "Get-CimInstance Win32_Process | Where-Object {{ ($_.Name -eq '{exe}') -and $_.CommandLine -and $_.CommandLine.ToLower().Contains('{needle}') }} | ForEach-Object {{ Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }}"
    );
    let args = vec![
        "-NoProfile".into(),
        "-NonInteractive".into(),
        "-Command".into(),
        ps,
    ];
    make_cmd("powershell.exe", &args, Path::new("."), env)
        .output()
        .is_ok()
}

/// Terminate the process tree associated with `name`, plus any `extra` PIDs
/// tracked by the current GUI. Returns false when nothing was associated.
pub(crate) fn kill_service(name: &str, extra: &[u32], env: &[(&str, String)]) -> bool {
    let snap = snapshot();
    let mut set: HashSet<u32> = service_pids(&snap, name).into_iter().collect();
    let mut stack = extra.to_vec();
    set.extend(stack.iter().copied());
    while let Some(pid) = stack.pop() {
        for p in &snap {
            if p.parent == pid && set.insert(p.pid) {
                stack.push(p.pid);
            }
        }
    }
    let gui_pids: HashSet<u32> = snap
        .iter()
        .filter(|p| p.name.eq_ignore_ascii_case("dev-gui.exe"))
        .map(|p| p.pid)
        .collect();
    set.retain(|pid| !gui_pids.contains(pid) && *pid != std::process::id());
    if set.is_empty() {
        return false;
    }

    // Kill only the top-level roots of the associated trees with /T so the
    // whole tree (air -> go binary, pnpm -> node vite) goes down together.
    let mut roots: Vec<u32> = set
        .iter()
        .copied()
        .filter(|pid| {
            let parent = snap
                .iter()
                .find(|p| p.pid == *pid)
                .map(|p| p.parent)
                .unwrap_or(0);
            !set.contains(&parent)
        })
        .collect();
    if roots.is_empty() {
        roots = set.into_iter().collect();
    }
    for pid in roots {
        let args = vec!["/PID".into(), pid.to_string(), "/T".into(), "/F".into()];
        let _ = make_cmd("taskkill", &args, Path::new("."), env).output();
    }
    true
}

#[cfg(test)]
mod tests {
    use super::*;

    fn info(pid: u32, parent: u32, name: &str, cmd: &str) -> ProcInfo {
        ProcInfo {
            pid,
            parent,
            name: name.into(),
            cmd: cmd.into(),
        }
    }

    #[test]
    fn associates_air_tree_and_excludes_gui() {
        let snap = vec![
            info(100, 1, "dev-gui.exe", "dev-gui.exe"),
            info(
                200,
                100,
                "air.exe",
                "\"C:\\Users\\snail\\go\\bin\\air.exe\" -c C:\\build\\air\\win\\admin-api.toml",
            ),
            info(
                201,
                200,
                "cmd.exe",
                "cmd /c C:\\build\\.dev-staging\\member\\server\\.air-admin-api\\admin-api.exe -f .dev-local/admin-api.yaml",
            ),
            info(
                202,
                201,
                "admin-api.exe",
                "C:\\build\\.dev-staging\\member\\server\\.air-admin-api\\admin-api.exe -f .dev-local/admin-api.yaml",
            ),
            info(300, 100, "cmd.exe", "cmd.exe /c pnpm dev"),
            info(301, 300, "node.exe", "node vite.js"),
        ];
        let pids = service_pids(&snap, "admin-api");
        assert_eq!(pids, vec![200, 201, 202]);
        assert_eq!(
            service_stack(&snap),
            Some(std::path::PathBuf::from("C:\\build\\.dev-staging\\member"))
        );
        assert_eq!(
            air_exe(&snap),
            Some("C:\\Users\\snail\\go\\bin\\air.exe".to_string())
        );
    }

    #[test]
    fn parses_listening_pids_exact_port() {
        let netstat = "\
Active Connections

  Proto  Local Address          Foreign Address        State           PID
  TCP    127.0.0.1:5280         0.0.0.0:0              LISTENING       7068
  TCP    [::]:5280              [::]:0                 LISTENING       7068
  TCP    127.0.0.1:52801        0.0.0.0:0              LISTENING       9999
  TCP    127.0.0.1:5279         0.0.0.0:0              ESTABLISHED     1234
";
        assert_eq!(parse_listening_pids(netstat, 5280), vec![7068]);
        assert!(parse_listening_pids(netstat, 5890).is_empty());
    }

    #[test]
    fn service_ports_match_readiness_probes() {
        assert_eq!(service_port("admin-api"), Some(5280));
        assert_eq!(service_port("jobs-runner"), Some(5890));
        assert_eq!(service_port("vite"), Some(5279));
        assert_eq!(service_port("file-sync"), None);
    }

    #[test]
    fn associates_file_sync_and_legacy_devsync() {
        assert!(matches(
            "file-sync",
            &info(
                500,
                100,
                "file-sync.exe",
                "file-sync.exe -root C:\\repo -staging C:\\repo\\build\\.dev-staging\\member"
            )
        ));
        assert!(matches(
            "file-sync",
            &info(
                501,
                100,
                "devsync.exe",
                "devsync.exe -root C:\\repo -staging C:\\repo\\build\\.dev-staging\\member"
            )
        ));
        assert!(!matches(
            "file-sync",
            &info(502, 100, "file-sync.exe", "file-sync.exe -help")
        ));
    }

    #[test]
    fn associates_vite_chain_up_to_gui() {
        let snap = vec![
            info(100, 1, "dev-gui.exe", "dev-gui.exe"),
            info(300, 100, "cmd.exe", "cmd.exe /c pnpm dev"),
            info(301, 300, "node.exe", "corepack\\pnpm.js dev"),
            info(302, 301, "pnpm-native.exe", "pnpm-native.exe dev"),
            info(303, 302, "cmd.exe", "cmd /d /s /c vite"),
            info(
                304,
                303,
                "node.exe",
                "node C:\\repo\\system\\admin\\node_modules\\vite\\bin\\vite.js",
            ),
        ];
        assert_eq!(
            service_pids_with_port(&snap, "vite", None),
            vec![300, 301, 302, 303, 304]
        );
    }
}
