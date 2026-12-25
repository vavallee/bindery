### Fixed
- **Release search rejects wrong-author books after numbered title prefixes.** Releases that put a leading number, article, or series marker before the title followed by a dash and a different author (such as `086 Fail-Safe - Eugene Burdick & Harvey Wheeler` when searching for *Fail Safe* by Marc Cameron) are now dropped instead of bypassing the author check. (#4631)
