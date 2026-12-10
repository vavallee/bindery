### Fixed
- **Garbled German release names are recognised** (#4273). A release named with `UngekÃ¼rzt`, `HÃ¶rbuch` or a similar garbled spelling now counts as tagged with that language, so a profile that does not allow it no longer grabs it. Releases that carry no language word at all are not affected. Thanks @LarrySequino for the report.
