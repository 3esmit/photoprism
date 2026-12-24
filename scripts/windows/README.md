# Windows shortcuts for exact copies

The Windows worker creates standard Shell Link files beside the exact copies it replaces.
The server still indexes the canonical original. The shortcut has the old filename plus
the .lnk extension.

Run duplicate-shortcuts.py with Windows Python 3.12 or later in the user account that
owns the originals. Pass --root with the Windows directory mounted as PhotoPrism
originals and --spool with the windows-shortcuts subdirectory of PhotoPrism storage.
Keep the worker executable and script outside any writable container mount.
Only the PhotoPrism service and the Windows account running the worker should have
access to the spool, since it carries filesystem requests.

When the worker is running, administrators with library-wide file permissions and
deletion enabled can open the shortcut preview from the SHA-1 groups. Confirmation
is required for the exact list shown in the preview. The worker checks the current
bytes, SHA-1 and NTFS metadata before removing a copy. Copies already indexed as
separate library items are excluded. The estimate is an upper bound based on
catalogued size. The result counts the logical bytes removed from the last link to
each file.

Run test-duplicate-shortcuts.ps1 on NTFS to test with temporary files.
