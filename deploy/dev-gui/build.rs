use std::env;
use std::fs;
use std::path::{Path, PathBuf};
use std::process::Command;

fn main() {
    println!("cargo:rerun-if-changed=assets/favicon.png");
    println!("cargo:rerun-if-changed=build.rs");
    if env::var("CARGO_CFG_TARGET_OS").as_deref() != Ok("windows") {
        return;
    }

    let out_dir = PathBuf::from(env::var_os("OUT_DIR").expect("OUT_DIR"));
    let ico = out_dir.join("favicon.ico");
    make_ico(Path::new("assets/favicon.png"), &ico).expect("build favicon.ico");

    let rc = out_dir.join("dev-gui.rc");
    let ico_path = ico.to_string_lossy().replace('\\', "\\\\");
    fs::write(&rc, format!("1 ICON \"{ico_path}\"\n")).expect("write .rc");

    let res = out_dir.join("dev-gui.res");
    let rc_exe = find_rc().expect("rc.exe not found (Windows SDK required to embed the icon)");
    let status = Command::new(&rc_exe)
        .current_dir(&out_dir)
        .args(["/nologo", "/fo"])
        .arg(&res)
        .arg(&rc)
        .status()
        .expect("run rc.exe");
    assert!(status.success(), "rc.exe failed");
    println!("cargo:rustc-link-arg={}", res.display());
}

/// Build a multi-resolution PNG-in-ICO from the favicon raster.
fn make_ico(src: &Path, dst: &Path) -> Result<(), Box<dyn std::error::Error>> {
    use image::codecs::png::PngEncoder;
    use image::{ColorType, ImageEncoder};

    let img = image::open(src)?.to_rgba8();
    let sizes = [16u32, 32, 48, 256];
    let mut pngs: Vec<(u32, Vec<u8>)> = Vec::new();
    for size in sizes {
        let scaled =
            image::imageops::resize(&img, size, size, image::imageops::FilterType::Lanczos3);
        let mut buf = Vec::new();
        PngEncoder::new(&mut buf).write_image(
            scaled.as_raw(),
            size,
            size,
            ColorType::Rgba8.into(),
        )?;
        pngs.push((size, buf));
    }

    let mut ico = Vec::new();
    ico.extend_from_slice(&0u16.to_le_bytes()); // reserved
    ico.extend_from_slice(&1u16.to_le_bytes()); // type: icon
    ico.extend_from_slice(&(pngs.len() as u16).to_le_bytes()); // count
    let mut offset = 6u32 + 16u32 * pngs.len() as u32;
    for (size, data) in &pngs {
        let dim = if *size >= 256 { 0u8 } else { *size as u8 };
        ico.push(dim); // width
        ico.push(dim); // height
        ico.push(0); // palette size
        ico.push(0); // reserved
        ico.extend_from_slice(&1u16.to_le_bytes()); // color planes
        ico.extend_from_slice(&32u16.to_le_bytes()); // bits per pixel
        ico.extend_from_slice(&(data.len() as u32).to_le_bytes());
        ico.extend_from_slice(&offset.to_le_bytes());
        offset += data.len() as u32;
    }
    for (_, data) in pngs {
        ico.extend_from_slice(&data);
    }
    fs::write(dst, ico)?;
    Ok(())
}

fn find_rc() -> Option<PathBuf> {
    if let Ok(out) = Command::new("where").arg("rc.exe").output() {
        if out.status.success() {
            if let Some(line) = String::from_utf8_lossy(&out.stdout).lines().next() {
                let p = PathBuf::from(line.trim());
                if p.is_file() {
                    return Some(p);
                }
            }
        }
    }
    let kits = PathBuf::from(r"C:\Program Files (x86)\Windows Kits\10\bin");
    let mut candidates = Vec::new();
    if let Ok(versions) = fs::read_dir(&kits) {
        for v in versions.flatten() {
            let p = v.path().join("x64").join("rc.exe");
            if p.is_file() {
                candidates.push(p);
            }
        }
    }
    candidates.sort();
    candidates.pop()
}
