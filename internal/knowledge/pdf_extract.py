import io
import json
import logging
import sys


def write_result(**result):
    output = json.dumps(result, ensure_ascii=False).encode("utf-8")
    sys.stdout.buffer.write(output)


def set_memory_limit():
    limit = 256 * 1024 * 1024
    if sys.platform == "win32":
        set_windows_memory_limit(limit)
    elif sys.platform == "linux":
        import resource

        resource.setrlimit(resource.RLIMIT_AS, (limit, limit))


def set_windows_memory_limit(limit):
    import ctypes
    from ctypes import wintypes

    class BasicLimits(ctypes.Structure):
        _fields_ = [
            ("per_process_user_time", ctypes.c_int64),
            ("per_job_user_time", ctypes.c_int64),
            ("flags", wintypes.DWORD),
            ("min_working_set", ctypes.c_size_t),
            ("max_working_set", ctypes.c_size_t),
            ("active_process_limit", wintypes.DWORD),
            ("affinity", ctypes.c_size_t),
            ("priority_class", wintypes.DWORD),
            ("scheduling_class", wintypes.DWORD),
        ]

    class ExtendedLimits(ctypes.Structure):
        _fields_ = [
            ("basic", BasicLimits),
            ("io_counters", ctypes.c_uint64 * 6),
            ("process_memory", ctypes.c_size_t),
            ("job_memory", ctypes.c_size_t),
            ("peak_process_memory", ctypes.c_size_t),
            ("peak_job_memory", ctypes.c_size_t),
        ]

    kernel = ctypes.WinDLL("kernel32", use_last_error=True)
    kernel.CreateJobObjectW.argtypes = (ctypes.c_void_p, wintypes.LPCWSTR)
    kernel.CreateJobObjectW.restype = wintypes.HANDLE
    kernel.SetInformationJobObject.argtypes = (
        wintypes.HANDLE, ctypes.c_int, ctypes.c_void_p, wintypes.DWORD
    )
    kernel.AssignProcessToJobObject.argtypes = (wintypes.HANDLE, wintypes.HANDLE)
    kernel.GetCurrentProcess.restype = wintypes.HANDLE
    kernel.CloseHandle.argtypes = (wintypes.HANDLE,)

    limits = ExtendedLimits()
    # Win32 JOB_OBJECT_LIMIT_PROCESS_MEMORY and JOB_OBJECT_LIMIT_ACTIVE_PROCESS.
    limits.basic.flags = 0x100 | 0x008
    limits.basic.active_process_limit = 1
    limits.process_memory = limit
    job = kernel.CreateJobObjectW(None, None)
    if not job:
        raise ctypes.WinError(ctypes.get_last_error())
    try:
        # Win32 JobObjectExtendedLimitInformation.
        if not kernel.SetInformationJobObject(job, 9, ctypes.byref(limits), ctypes.sizeof(limits)):
            raise ctypes.WinError(ctypes.get_last_error())
        if not kernel.AssignProcessToJobObject(job, kernel.GetCurrentProcess()):
            raise ctypes.WinError(ctypes.get_last_error())
    finally:
        kernel.CloseHandle(job)


class ReadWarnings(logging.Handler):
    seen = False

    def emit(self, _record):
        self.seen = True


def read_page(page):
    if page.rotation % 360 or page.get("/Annots"):
        return {"issue": "unsupported_page"}
    contents = page.get_contents()
    if contents is None:
        return {"issue": "no_text"}
    for operands, operator in contents.operations:
        if operator in {b"Do", b"INLINE IMAGE", b"sh", b"W", b"W*", b"gs"}:
            return {"issue": "unsupported_page"}
        if operator == b"Tr" and operands != [0]:
            return {"issue": "unsupported_page"}
        if operator in {b"BDC", b"BMC"} and (
            not operands or operands[0] == "/OC" or "/ActualText" in str(operands[-1])
        ):
            return {"issue": "unsupported_page"}

    text = page.extract_text().strip()
    if not text:
        return {"issue": "no_text"}
    if any(character == "\ufffd" or (not character.isprintable() and character not in "\t\n\r") for character in text):
        return {"issue": "unreadable_page"}
    layout = page.extract_text(extraction_mode="layout", layout_mode_space_vertically=False)
    if normalized_lines(text) != normalized_lines(layout):
        return {"text": text, "issue": "unstable_layout"}
    return {"text": text}


def normalized_lines(text):
    return ["".join(line.split()) for line in text.splitlines() if line.strip()]


def disable_jbig2(*_args, **_kwargs):
    raise ValueError("JBIG2 not supported")


def main():
    try:
        from pypdf import PdfReader, __version__, filters
        from pypdf.errors import FileNotDecryptedError, WrongPasswordError

        if __version__ != "6.21.4":
            write_result(issue="unavailable")
            return
    except ImportError:
        write_result(issue="unavailable")
        return

    # Limit decompression inside the parser, including cross-reference and font streams.
    # Block the decoder that would launch an external command for JBIG2.
    stream_limit = 2 * 1024 * 1024
    for name in (
        "FLATE_MAX_BUFFER_SIZE",
        "FLATE_MAX_ROW_LENGTH",
        "LZW_MAX_OUTPUT_LENGTH",
        "MAX_ARRAY_BASED_STREAM_OUTPUT_LENGTH",
        "MAX_DECLARED_STREAM_LENGTH",
        "RUN_LENGTH_MAX_OUTPUT_LENGTH",
        "ZLIB_MAX_OUTPUT_LENGTH",
        "ZLIB_MAX_RECOVERY_INPUT_LENGTH",
    ):
        setattr(filters, name, min(getattr(filters, name), stream_limit))
    filters.JBIG2Decode.decode = staticmethod(disable_jbig2)

    logger = logging.getLogger("pypdf")
    warnings = ReadWarnings(level=logging.WARNING)
    logger.addHandler(warnings)
    logger.propagate = False
    try:
        raw = sys.stdin.buffer.read(stream_limit + 1)
        if len(raw) > stream_limit:
            write_result(issue="file_limit")
            return
        reader = PdfReader(io.BytesIO(raw), strict=True)
        if reader.is_encrypted:
            write_result(issue="encrypted")
            return
        if any(key in reader.root_object for key in ("/AcroForm", "/OCProperties")):
            write_result(issue="unsupported_document")
            return
        page_count = len(reader.pages)
        if warnings.seen or page_count == 0:
            write_result(issue="unreadable_document")
            return
        if page_count > 12:
            write_result(issue="page_limit")
            return
    except (FileNotDecryptedError, WrongPasswordError):
        write_result(issue="encrypted")
        return
    except Exception:
        write_result(issue="unreadable_document")
        return

    pages = []
    text_size = 0
    for index in range(page_count):
        warnings.seen = False
        try:
            result = read_page(reader.pages[index])
        except Exception:
            result = {"issue": "unreadable_page"}
        if warnings.seen and "issue" not in result:
            result["issue"] = "unreadable_page"
        text_size += len(result.get("text", "").encode("utf-8"))
        if text_size > 128 * 1024:
            write_result(issue="text_limit", pages=pages, page=index + 1)
            return
        pages.append({"page": index + 1, **result})

    write_result(pages=pages)


try:
    set_memory_limit()
except OSError:
    write_result(issue="unavailable")
else:
    main()
