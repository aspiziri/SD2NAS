#!/bin/sh
# Rebuilds the Set date fixture (MYPR-611) from exiftool's own NikonD70.jpg
# (testdata/exiftool), in the runtime image's Alpine:
#
#   docker run --rm -v "$PWD/testdata:/td" alpine:3.22.8 sh /td/setdate/make.sh
#
#   brokenpreview.jpg  a Nikon photo with no date, as Windows Photo Viewer
#                      leaves one it rotated: an XMP packet after the EXIF,
#                      and the maker note's PreviewImageStart left pointing
#                      into that packet's padding, so its "PreviewImage" is
#                      26 bytes of spaces, not a JPEG. A
#                      Coolpix S51 photo the owner rotated in 2010 is like
#                      this; exiftool drops such a preview when it writes
#                      the file. No one's pixels: the picture is exiftool's.
set -e
command -v exiftool >/dev/null || apk add --no-cache -q exiftool python3
cd "$(dirname "$0")"
cp ../exiftool/NikonD70.jpg brokenpreview.jpg
exiftool -q -overwrite_original -AllDates= "-XMP-xmp:CreatorTool=Microsoft Windows Photo Viewer 6.1.7600.16385" brokenpreview.jpg
reported=$(exiftool -s3 -n -PreviewImageStart brokenpreview.jpg)
python3 - brokenpreview.jpg "$reported" <<'EOF'
import struct, sys
p, reported = sys.argv[1], int(sys.argv[2])
d = bytearray(open(p, 'rb').read())
tiff = d.find(b'Exif\0\0') + 6
# The maker note's PreviewIFD entry: PreviewImageStart (0x0201), LONG, count 1, big-endian.
mn = d.find(b'Nikon\0')
i = d.find(struct.pack('>HHI', 0x0201, 4, 1), mn)
stored = struct.unpack('>I', d[i + 8:i + 12])[0]
delta = reported - stored  # exiftool reports it from the EXIF header, the entry stores it from the maker note's
# Into the first full line of the XMP padding (100 spaces): the 26 bytes read are spaces.
xmp = d.find(b'http://ns.adobe.com/xap/1.0/')
pad = d.find(b'\n' + b' ' * 100 + b'\n', xmp) + 1
target = pad + 30
d[i + 8:i + 12] = struct.pack('>I', target - tiff - delta)
open(p, 'wb').write(d)
EOF
# Read as SD2NAS reads it (every tag, -b): naming PreviewImage would have exiftool reject it.
exiftool -j -a -b -G1 brokenpreview.jpg | grep -q '"PreviewIFD:PreviewImage": "                          "'
echo "brokenpreview.jpg: its PreviewImage is XMP padding"
