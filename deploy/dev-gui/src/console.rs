//! Read console output of external dev service processes.
//!
//! Services launched outside the GUI (or by an earlier GUI run) can be
//! inspected with `AttachConsole` + `CONOUT$`, snapshotting the screen buffer
//! without disturbing the target process. The caller diffs successive
//! snapshots and sends newly appended lines to the corresponding log tab.

/// FreeConsole/AttachConsole clears the GUI process's standard handles, which
/// makes later `Command::spawn` fail with ERROR_INVALID_HANDLE (os error 6).
/// Snapshot the original handles once and restore them after every detach.
#[cfg(windows)]
fn saved_std_handles() -> (usize, usize, usize) {
    use std::ffi::c_void;
    use std::sync::OnceLock;

    extern "system" {
        fn GetStdHandle(n_std_handle: u32) -> *mut c_void;
    }
    const STD_INPUT_HANDLE: u32 = -10i32 as u32;
    const STD_OUTPUT_HANDLE: u32 = -11i32 as u32;
    const STD_ERROR_HANDLE: u32 = -12i32 as u32;

    static STD: OnceLock<(usize, usize, usize)> = OnceLock::new();
    *STD.get_or_init(|| unsafe {
        (
            GetStdHandle(STD_INPUT_HANDLE) as usize,
            GetStdHandle(STD_OUTPUT_HANDLE) as usize,
            GetStdHandle(STD_ERROR_HANDLE) as usize,
        )
    })
}

#[cfg(windows)]
pub(crate) fn read_console_lines(pid: u32) -> Vec<String> {
    use std::ffi::c_void;

    #[repr(C)]
    #[derive(Clone, Copy)]
    struct Coord {
        x: i16,
        y: i16,
    }

    #[repr(C)]
    struct SmallRect {
        left: i16,
        top: i16,
        right: i16,
        bottom: i16,
    }

    #[repr(C)]
    struct ConsoleScreenBufferInfo {
        size: Coord,
        cursor_position: Coord,
        attributes: u16,
        window: SmallRect,
        maximum_window_size: Coord,
    }

    extern "system" {
        fn FreeConsole() -> i32;
        fn AttachConsole(process_id: u32) -> i32;
        fn CreateFileW(
            file_name: *const u16,
            desired_access: u32,
            share_mode: u32,
            security_attributes: *const c_void,
            creation_disposition: u32,
            flags_and_attributes: u32,
            template_file: *mut c_void,
        ) -> *mut c_void;
        fn GetConsoleScreenBufferInfo(
            console_output_handle: *mut c_void,
            buffer_info: *mut ConsoleScreenBufferInfo,
        ) -> i32;
        fn ReadConsoleOutputCharacterW(
            console_output_handle: *mut c_void,
            character_buffer: *mut u16,
            length: u32,
            read_coord: Coord,
            number_of_chars_read: *mut u32,
        ) -> i32;
        fn SetStdHandle(n_std_handle: u32, handle: *mut c_void) -> i32;
        fn CloseHandle(handle: *mut c_void) -> i32;
    }

    const STD_INPUT_HANDLE: u32 = -10i32 as u32;
    const STD_OUTPUT_HANDLE: u32 = -11i32 as u32;
    const STD_ERROR_HANDLE: u32 = -12i32 as u32;
    const GENERIC_READ: u32 = 0x8000_0000;
    const GENERIC_WRITE: u32 = 0x4000_0000;
    const FILE_SHARE_READ: u32 = 1;
    const FILE_SHARE_WRITE: u32 = 2;
    const OPEN_EXISTING: u32 = 3;
    const MAX_ROWS: i16 = 400;
    const MAX_COLS: usize = 512;
    // "CONOUT$" as UTF-16LE, null terminated.
    const CONOUT: &[u16] = &[
        b'C' as u16,
        b'O' as u16,
        b'N' as u16,
        b'O' as u16,
        b'U' as u16,
        b'T' as u16,
        b'$' as u16,
        0,
    ];

    let std_handles = saved_std_handles();
    // Always detach before and after, otherwise a failed attach can leave this
    // process bound to a stale console (and block the next attach).
    struct Detach((usize, usize, usize));
    impl Drop for Detach {
        fn drop(&mut self) {
            unsafe {
                FreeConsole();
                SetStdHandle(STD_INPUT_HANDLE, self.0 .0 as *mut c_void);
                SetStdHandle(STD_OUTPUT_HANDLE, self.0 .1 as *mut c_void);
                SetStdHandle(STD_ERROR_HANDLE, self.0 .2 as *mut c_void);
            }
        }
    }

    unsafe {
        FreeConsole();
        if AttachConsole(pid) == 0 {
            SetStdHandle(STD_INPUT_HANDLE, std_handles.0 as *mut c_void);
            SetStdHandle(STD_OUTPUT_HANDLE, std_handles.1 as *mut c_void);
            SetStdHandle(STD_ERROR_HANDLE, std_handles.2 as *mut c_void);
            return Vec::new();
        }
        let _detach = Detach(std_handles);

        let handle = CreateFileW(
            CONOUT.as_ptr(),
            GENERIC_READ | GENERIC_WRITE,
            FILE_SHARE_READ | FILE_SHARE_WRITE,
            std::ptr::null(),
            OPEN_EXISTING,
            0,
            std::ptr::null_mut(),
        );
        if handle.is_null() || handle == usize::MAX as *mut c_void {
            return Vec::new();
        }
        struct Handle(*mut c_void);
        impl Drop for Handle {
            fn drop(&mut self) {
                unsafe {
                    CloseHandle(self.0);
                }
            }
        }
        let _handle = Handle(handle);

        let mut info = ConsoleScreenBufferInfo {
            size: Coord { x: 0, y: 0 },
            cursor_position: Coord { x: 0, y: 0 },
            attributes: 0,
            window: SmallRect {
                left: 0,
                top: 0,
                right: 0,
                bottom: 0,
            },
            maximum_window_size: Coord { x: 0, y: 0 },
        };
        if GetConsoleScreenBufferInfo(handle, &mut info) == 0
            || info.size.x <= 0
            || info.size.y <= 0
        {
            return Vec::new();
        }

        let width = (info.size.x as usize).min(MAX_COLS);
        let height = info.size.y;
        let rows = ordered_rows(info.cursor_position.y, height, MAX_ROWS.min(height));
        let mut raw = Vec::with_capacity(rows.len());
        let mut buf = vec![0u16; width];
        for y in rows {
            let mut read = 0u32;
            if ReadConsoleOutputCharacterW(
                handle,
                buf.as_mut_ptr(),
                width as u32,
                Coord { x: 0, y },
                &mut read,
            ) == 0
            {
                continue;
            }
            let text = String::from_utf16_lossy(&buf[..(read as usize).min(width)]);
            raw.push(text.trim_end().to_string());
        }
        merge_wrapped(raw, width)
    }
}

#[cfg(not(windows))]
pub(crate) fn read_console_lines(_pid: u32) -> Vec<String> {
    Vec::new()
}

/// Row indices in chronological order, ending at the console cursor (which
/// points at the next write position). Handles both an unfilled buffer and a
/// wrapped ring buffer.
fn ordered_rows(cursor_y: i16, height: i16, count: i16) -> Vec<i16> {
    if height <= 0 || count <= 0 {
        return Vec::new();
    }
    let count = count.min(height);
    let start = (cursor_y - count + 1).rem_euclid(height);
    (0..count).map(|i| (start + i) % height).collect()
}

/// The console wraps a long line exactly at the buffer width; rejoin such
/// continuation rows so a log line is not split across two entries.
fn merge_wrapped(rows: Vec<String>, width: usize) -> Vec<String> {
    let mut out: Vec<String> = Vec::new();
    let mut prev_full = false;
    for row in rows {
        if row.is_empty() {
            prev_full = false;
            continue;
        }
        let full = width > 0 && row.chars().count() >= width;
        if prev_full {
            out.last_mut().unwrap().push_str(&row);
        } else {
            out.push(row);
        }
        prev_full = full;
    }
    out
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn ordered_rows_wraps_around_cursor() {
        assert_eq!(ordered_rows(2, 5, 4), vec![4, 0, 1, 2]);
        assert_eq!(ordered_rows(2, 5, 5), vec![3, 4, 0, 1, 2]);
        assert_eq!(ordered_rows(0, 5, 3), vec![3, 4, 0]);
    }

    #[test]
    fn merge_wrapped_rejoins_full_width_rows() {
        let rows = vec!["a".repeat(10), "bc".into(), "short".into(), "next".into()];
        assert_eq!(
            merge_wrapped(rows, 10),
            vec![
                format!("{}bc", "a".repeat(10)),
                "short".into(),
                "next".into()
            ]
        );
    }
}
