# ExifTool test images

These files are copied unchanged from the `t/images/` folder of
Image-ExifTool 13.30 (https://exiftool.org, also on CPAN as
`Image-ExifTool-13.30.tar.gz`). They are small images that keep the
metadata layout of real cameras and editors, which SD2NAS's Shift times
tests run exiftool against (`TestShiftTagChecksOnCameraFiles` in
`internal/checks/shift_test.go`, MYPR-588):

| File | Why it is here |
|---|---|
| `GoPro.jpg` | A GoPro still: exiftool repacks its EXIF, so the thumbnail's offset moves |
| `NikonD70.jpg` | A Nikon with maker notes: the same repacking |
| `Ricoh2.jpg` | Ricoh maker note dates exiftool can't shift |
| `CasioQVCI.jpg` | A read-only Casio maker note date |
| `IPTC.jpg` | An IPTC date without a time, and a time without a date |
| `AFCP.jpg` | A second IPTC block (`IPTC2:DateCreated`) |

ExifTool is Copyright 2003-2025, Phil Harvey. From its README: "This is
free software; you can redistribute it and/or modify it under the same
terms as Perl itself (either the Perl Artistic License or GPL)."
