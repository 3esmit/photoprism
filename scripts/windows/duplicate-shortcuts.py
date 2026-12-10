"""PhotoPrism's native Windows worker for verified duplicate-to-shortcut replacement."""

import argparse
import contextlib
import ctypes as C
from ctypes import wintypes as W
import hashlib
import json
import msvcrt
import os
from pathlib import Path
import re
import time
import uuid

kernel = C.WinDLL("kernel32", use_last_error=True)
ole = C.OleDLL("ole32")
security = C.WinDLL("advapi32", use_last_error=True)
invalid_handle = C.c_void_p(-1).value
unsafe_attributes = 0x400 | 0x1000 | 0x4000 | 0x40000 | 0x400000
for name, arguments, result in [
    ("CreateFileW", [W.LPCWSTR, W.DWORD, W.DWORD, W.LPVOID, W.DWORD, W.DWORD, W.HANDLE], W.HANDLE),
    ("GetFileInformationByHandleEx", [W.HANDLE, C.c_int, W.LPVOID, W.DWORD], W.BOOL),
    ("SetFileInformationByHandle", [W.HANDLE, C.c_int, W.LPVOID, W.DWORD], W.BOOL),
    ("CloseHandle", [W.HANDLE], W.BOOL),
    ("FindFirstStreamW", [W.LPCWSTR, C.c_int, W.LPVOID, W.DWORD], W.HANDLE),
    ("FindNextStreamW", [W.HANDLE, W.LPVOID], W.BOOL),
    ("FindClose", [W.HANDLE], W.BOOL),
    ("LocalFree", [W.LPVOID], W.LPVOID),
]:
    function = getattr(kernel, name)
    function.argtypes = arguments
    function.restype = result
security.GetNamedSecurityInfoW.argtypes = [W.LPWSTR, C.c_int, W.DWORD] + [C.POINTER(W.LPVOID)] * 5
security.GetNamedSecurityInfoW.restype = W.DWORD
security.ConvertSecurityDescriptorToStringSecurityDescriptorW.argtypes = [
    W.LPVOID, W.DWORD, W.DWORD, C.POINTER(W.LPWSTR), C.POINTER(W.DWORD)
]


class Skip(ValueError):
    pass


class Stream(C.Structure):
    _fields_ = [("size", C.c_longlong), ("name", W.WCHAR * 296)]


def wide(path):
    return "\\\\?\\" + str(path)


def component(name):
    stem = name.split(".")[0].upper()
    return (bool(name) and name not in (".", "..") and not name.endswith((".", " "))
            and not re.search(r'[<>:"\\|?*\x00-\x1f]', name)
            and stem not in {"CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$"}
            and not re.fullmatch(r"(COM|LPT)[1-9¹²³]", stem))


def safe_path(root, relative):
    parts = relative.split("/")
    if not all(map(component, parts)) or len(parts) > 256:
        raise Skip("unsafe_path")
    if len(relative) > 3000 or parts[-1].lower().endswith(".lnk"):
        raise Skip("unsafe_path")
    return root.joinpath(*parts)


def open_handle(path, access, share, directory=False):
    flags = 0x00200000 | 0x00100000  # OPEN_REPARSE_POINT | OPEN_NO_RECALL
    if directory:
        flags |= 0x02000000  # BACKUP_SEMANTICS
    handle = kernel.CreateFileW(wide(path), access, share, None, 3, flags, None)
    if handle == invalid_handle:
        raise C.WinError(C.get_last_error())
    info = (W.DWORD * 2)()
    if not kernel.GetFileInformationByHandleEx(handle, 9, info, C.sizeof(info)):
        error = C.WinError(C.get_last_error())
        kernel.CloseHandle(handle)
        raise error
    if info[0] & unsafe_attributes or bool(info[0] & 0x10) != directory:
        kernel.CloseHandle(handle)
        raise Skip("unsafe_attributes")
    return handle


def protect_directories(stack, paths):
    # Hold directory handles without delete sharing so a parent cannot be exchanged during use.
    parents = {directory for path in paths for directory in path.parents}
    for directory in sorted(parents, key=lambda p: (len(p.parts), str(p))):
        handle = open_handle(directory, 0x80, 3, directory=True)
        stack.callback(kernel.CloseHandle, handle)


def open_data(stack, path, delete=False):
    handle = open_handle(path, 0x80000000 | (0x10000 if delete else 0), 1)
    try:
        descriptor = msvcrt.open_osfhandle(handle, os.O_RDONLY | os.O_BINARY)
    except BaseException:
        kernel.CloseHandle(handle)
        raise
    data = stack.enter_context(os.fdopen(descriptor, "rb"))
    return data, handle


def has_extra_streams(path):
    info = Stream()
    handle = kernel.FindFirstStreamW(wide(path), 0, C.byref(info), 0)
    if handle == invalid_handle:
        raise C.WinError(C.get_last_error())
    try:
        while True:
            if info.name != "::$DATA":
                return True
            if not kernel.FindNextStreamW(handle, C.byref(info)):
                if C.get_last_error() != 38:
                    raise C.WinError(C.get_last_error())
                return False
    finally:
        kernel.FindClose(handle)


def acl(path):
    sd = W.LPVOID()
    result = security.GetNamedSecurityInfoW(wide(path), 1, 7, None, None, None, None, C.byref(sd))
    if result:
        raise C.WinError(result)
    text = W.LPWSTR()
    try:
        if not security.ConvertSecurityDescriptorToStringSecurityDescriptorW(sd, 1, 7, C.byref(text), None):
            raise C.WinError(C.get_last_error())
        return text.value
    finally:
        if text:
            kernel.LocalFree(C.cast(text, W.LPVOID))
        kernel.LocalFree(sd)


def method(pointer, index, result, *types):
    table = C.cast(pointer, C.POINTER(C.POINTER(C.c_void_p))).contents
    return C.WINFUNCTYPE(result, C.c_void_p, *types)(table[index])


def guid(value):
    return (C.c_ubyte * 16).from_buffer_copy(uuid.UUID(value).bytes_le)


def hresult(code):
    if code < 0:
        raise OSError(f"Windows Shell Link error {code & 0xffffffff:08x}")


@contextlib.contextmanager
def shell_document():
    clsid = guid("00021401-0000-0000-c000-000000000046")
    shell_link = guid("000214f9-0000-0000-c000-000000000046")
    persist_file = guid("0000010b-0000-0000-c000-000000000046")
    link = C.c_void_p()
    ole.CoCreateInstance(C.byref(clsid), None, 1, C.byref(shell_link), C.byref(link))
    try:
        document = C.c_void_p()
        hresult(method(link, 0, C.c_long, W.LPVOID, W.LPVOID)(
            link, C.byref(persist_file), C.byref(document)))
        try:
            yield link, document
        finally:
            method(document, 2, W.ULONG)(document)
    finally:
        method(link, 2, W.ULONG)(link)


def save_shortcut(destination, target):
    """Use the Windows IShellLinkW implementation to write a standard .lnk."""
    with shell_document() as (link, document):
        hresult(method(link, 20, C.c_long, W.LPCWSTR)(link, str(target)))  # SetPath
        hresult(method(document, 6, C.c_long, W.LPCWSTR, W.BOOL)(document, str(destination), True))


def matches_shortcut(shortcut, target):
    """Read the stored target without resolving it or accessing the destination."""
    with shell_document() as (link, document):
        hresult(method(document, 5, C.c_long, W.LPCWSTR, W.DWORD)(document, str(shortcut), 0))
        buffer = C.create_unicode_buffer(32768)
        hresult(method(link, 3, C.c_long, W.LPWSTR, C.c_int, W.LPVOID, W.DWORD)(
            link, buffer, len(buffer), None, 4))  # SLGP_RAWPATH
        return Path(buffer.value) == target



def remove_open_file(handle):
    # POSIX disposition unlinks the specific directory entry opened by this handle.
    # It does not delete another name for the same underlying file.
    flags = W.DWORD(0x1 | 0x2)  # DELETE | POSIX_SEMANTICS
    if not kernel.SetFileInformationByHandle(handle, 21, C.byref(flags), C.sizeof(flags)):
        raise C.WinError(C.get_last_error())


def replace(root, item):
    main = safe_path(root, item["Original"])
    copy = safe_path(root, item["Copy"])
    hash_value = item["Hash"]
    if main == copy or not re.fullmatch(r"[0-9a-f]{40}", hash_value):
        raise Skip("unsafe_path")
    shortcut = copy.with_name(copy.name + ".lnk")
    with contextlib.ExitStack() as stack:
        protect_directories(stack, (main, copy))
        if os.path.lexists(shortcut):
            if os.path.lexists(copy):
                raise Skip("shortcut_exists")
            # The previous batch may have been interrupted after publishing and deleting.
            # Reconcile the catalog only when the original and the stored path still match.
            open_data(stack, shortcut)
            original, _ = open_data(stack, main)
            if matches_shortcut(shortcut, main) and hashlib.file_digest(original, "sha1").hexdigest() == hash_value:
                return {"Status": "replaced", "Bytes": 0}
            raise Skip("shortcut_exists")
        duplicate, duplicate_handle = open_data(stack, copy, delete=True)
        duplicate_info = os.fstat(duplicate.fileno())
        main_info = main.lstat()
        same_file = (main_info.st_dev, main_info.st_ino) == (duplicate_info.st_dev, duplicate_info.st_ino)
        if same_file and main.resolve(strict=True) == copy.resolve(strict=True):
            raise Skip("unsafe_path")
        if duplicate_info.st_file_attributes & 1:
            raise Skip("file_in_use")
        if getattr(main_info, "st_file_attributes", 0) & unsafe_attributes:
            raise Skip("unsafe_attributes")
        original = duplicate if same_file else open_data(stack, main)[0]
        if not same_file and has_extra_streams(copy):
            raise Skip("extra_streams")
        digest = hashlib.sha1()
        while True:
            block = duplicate.read(1024 * 1024)
            if not same_file and original.read(1024 * 1024) != block:
                raise Skip("content_changed")
            if not block:
                break
            digest.update(block)
        if digest.hexdigest() != hash_value:
            raise Skip("content_changed")
        temporary = copy.with_name(".photoprism-" + uuid.uuid4().hex + ".lnk")
        published = False
        try:
            # Reserve the random name before passing it to the Windows Shell.
            with temporary.open("xb"):
                pass
            save_shortcut(temporary, main)
            if temporary.stat().st_size <= 76:
                raise Skip("shortcut_failed")
            if acl(temporary) != acl(copy):
                raise Skip("permissions_differ")
            os.rename(temporary, shortcut)  # Windows rename refuses to overwrite.
            published = True
            remove_open_file(duplicate_handle)
        finally:
            # If deleting the copy fails, the tag remains visible and the copy remains intact.
            # A published shortcut is kept, since another process may have opened or edited it.
            if not published:
                temporary.unlink(missing_ok=True)
    if os.path.lexists(copy):
        raise Skip("file_in_use")
    freed = duplicate_info.st_size if duplicate_info.st_nlink == 1 else 0
    return {"Status": "replaced", "Bytes": freed}


def process(root, pairs):
    results = []
    for item in pairs:
        try:
            results.append(replace(root, item))
        except Skip as error:
            results.append({"Status": "skipped", "Reason": str(error)})
        except FileNotFoundError:
            results.append({"Status": "skipped", "Reason": "missing"})
        except OSError as error:
            code = getattr(error, "winerror", None)
            results.append({"Status": "skipped", "Reason": "file_in_use" if code in (5, 32, 33) else "windows_error"})
    return results


def write_json(path, obj):
    temporary = path.with_name(path.name + ".tmp")
    temporary.write_text(json.dumps(obj), encoding="utf-8")
    os.replace(temporary, path)


def serve(root, spool):
    if os.name != "nt" or not root.is_absolute() or not root.is_dir():
        raise ValueError("The worker requires a local Windows originals directory")
    spool.mkdir(exist_ok=True)
    mutex = kernel.CreateMutexW
    mutex.argtypes = [W.LPVOID, W.BOOL, W.LPCWSTR]
    mutex.restype = W.HANDLE
    name = "Local\\PhotoPrismShortcuts-" + hashlib.sha256(os.fsencode(spool)).hexdigest()
    handle = mutex(None, False, name)
    if not handle or C.get_last_error() == 183:
        if handle:
            kernel.CloseHandle(handle)
        return
    ole.CoInitializeEx(None, 2)
    try:
        while True:
            write_json(spool / "ready", {"Time": int(time.time())})
            for request in spool.glob("*.request"):
                if not re.fullmatch(r"[0-9a-f]{32}\.request", request.name):
                    continue
                reply = request.with_suffix(".response")
                try:
                    if time.time() - request.stat().st_mtime > 120 or request.stat().st_size > 512 * 1024:
                        continue
                    pairs = json.loads(request.read_bytes())["Pairs"]
                    if not isinstance(pairs, list) or len(pairs) > 32:
                        raise ValueError("invalid batch")
                    write_json(reply, {"Results": process(root, pairs)})
                except (OSError, ValueError, TypeError, KeyError):
                    write_json(reply, {"Error": True})
                finally:
                    request.unlink(missing_ok=True)
            for reply in spool.glob("*.response"):
                if time.time() - reply.stat().st_mtime > 1800:
                    reply.unlink(missing_ok=True)
            time.sleep(1)
    finally:
        ole.CoUninitialize()
        kernel.CloseHandle(handle)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--root", required=True, type=Path)
    parser.add_argument("--spool", required=True, type=Path)
    args = parser.parse_args()
    serve(args.root.absolute(), args.spool.absolute())
