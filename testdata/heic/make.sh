#!/bin/sh
# Rebuilds 20261204_032517000_iOS.heic, the HEIC test fixture. Go can't
# encode HEVC, so unlike the other fixtures (internal/media/mediatest) this
# one is made with libheif and exiftool, in the runtime image's Alpine:
#
#   docker run --rm -v "$PWD/testdata/heic:/out" alpine:3.22.8 sh /out/make.sh
#
# It has the shape of an iPhone photo without anyone's pixels or location:
# a 1024x1536 grid of 2x3 HEVC tiles (rows red, white, blue, so a decode
# that misplaces tiles shows), no embedded thumbnail or JPEG preview, and
# an Exif item with an iPhone's tags. The capture time is 19:25:17 local at
# UTC-8 on Dec 3; the name is the UTC time, Dec 4, as OneDrive names iPhone
# uploads. GPS carries the UTC time only, no coordinates.
set -e
apk add --no-cache -q libheif-tools exiftool ffmpeg
cd /out
tiles=$(mktemp -d)
for y in 0 1 2; do
	case $y in 0) c=red ;; 1) c=white ;; 2) c=blue ;; esac
	for x in 0 1; do
		ffmpeg -nostdin -v error -f lavfi -i "color=c=$c:s=512x512" -frames:v 1 -q:v 2 "$tiles/tile-0$y-0$x.jpg"
	done
done
heif-enc -q 30 -T "$tiles/tile-00-00.jpg" -o grid.heic
rm -r "$tiles"
exiftool -q -overwrite_original \
	-Make=Apple '-Model=iPhone 16 Pro' -Software=27.2.1 -Orientation#=1 \
	'-DateTimeOriginal=2026:12:03 19:25:17' '-CreateDate=2026:12:03 19:25:17' '-ModifyDate=2026:12:03 19:25:17' \
	-OffsetTimeOriginal=-08:00 -OffsetTime=-08:00 -OffsetTimeDigitized=-08:00 \
	-GPSDateStamp=2026:12:04 -GPSTimeStamp=03:25:17 \
	grid.heic
mv grid.heic 20261204_032517000_iOS.heic
