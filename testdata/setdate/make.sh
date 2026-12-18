#!/bin/sh
# Rebuilds the Set date fixture (MYPR-611) from exiftool's own NikonD70.jpg
# (testdata/exiftool), in the runtime image's Alpine:
#
#   docker run --rm -v "$PWD/testdata:/td" alpine:3.22.8 sh /td/setdate/make.sh
#
#   brokenpreview.jpg  a Nikon photo with no date, as Windows Photo Viewer
#                      leaves one it rotated: placeholder DateTimeOriginal
#                      and CreateDate (0000:00:00 00:00:00) and the edit's
#                      ModifyDate, an XMP packet after the EXIF, and the
#                      maker note's PreviewImageStart left pointing into
#                      that packet, so its "PreviewImage" is the end of the
#                      padding, the packet's closing and the next segment's
#                      marker: not a JPEG, and not text (SD2NAS reads it as
#                      "base64:ICAg…", as it reads the real one). A
#                      Coolpix S51 photo the owner rotated in 2010 is like
#                      this; exiftool drops such a preview when it writes
#                      the file. No one's pixels: the picture is exiftool's.
set -e
command -v exiftool >/dev/null || apk add --no-cache -q exiftool python3
cd "$(dirname "$0")"
cp ../exiftool/NikonD70.jpg brokenpreview.jpg
exiftool -q -overwrite_original -AllDates= "-XMP-xmp:CreatorTool=Microsoft Windows Photo Viewer 6.1.7600.16385" brokenpreview.jpg
exiftool -q -overwrite_original "-DateTimeOriginal#=0000:00:00 00:00:00" "-CreateDate#=0000:00:00 00:00:00" \
	"-ModifyDate=2004:05:16 16:40:24" brokenpreview.jpg
reported=$(exiftool -s3 -n -PreviewImageStart brokenpreview.jpg)
python3 - brokenpreview.jpg "$reported" <<'EOF'
import struct, sys
p, reported = sys.argv[1], int(sys.argv[2])
d = bytearray(open(p, 'rb').read())
# The maker note's PreviewIFD entry: PreviewImageStart (0x0201), LONG, count 1, big-endian.
mn = d.find(b'Nikon\0')
i = d.find(struct.pack('>HHI', 0x0201, 4, 1), mn)
stored = struct.unpack('>I', d[i + 8:i + 12])[0]
delta = reported - stored  # exiftool reports where it is in the file; the entry stores it from the maker note's start
# The 26 bytes read end 2 bytes past the XMP packet: the last of its
# padding, its <?xpacket end='w'?>, and the next segment's marker (FF ..).
xmp = d.find(b'http://ns.adobe.com/xap/1.0/')
end = d.find(b'?>', d.find(b'<?xpacket end', xmp)) + 2
assert d[end] == 0xFF, 'no segment marker after the XMP packet'
target = end + 2 - 26
d[i + 8:i + 12] = struct.pack('>I', target - delta)
open(p, 'wb').write(d)
EOF
# Read as SD2NAS reads it (every tag, -b): naming PreviewImage would have exiftool reject it.
tags=$(exiftool -j -a -b -G1 brokenpreview.jpg)
echo "$tags" | grep -q '"PreviewIFD:PreviewImage": "base64:ICAg'
echo "$tags" | grep -q '"ExifIFD:DateTimeOriginal": "0000:00:00 00:00:00"'
echo "brokenpreview.jpg: its PreviewImage is the end of its XMP packet, read as base64"
