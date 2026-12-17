#!/bin/sh
# Rebuilds the Shift times fixtures (MYPR-588): small files with real
# picture and video data and the tag layout of the cameras the archive's
# Shift times is for, without anyone's pixels or location. Go can't encode
# H.264 or AAC, so like testdata/heic they are made in the runtime image's
# Alpine:
#
#   docker run --rm -v "$PWD/testdata/shift:/out" alpine:3.22.8 sh /out/make.sh
#
#   gopro.JPG  a GoPro HERO3+ still whose clock was reset: 2010-01-21
#              10:05:33, IFD0/ExifIFD dates, an IFD1 thumbnail.
#   gopro.MP4  a GoPro HERO3+ clip from the same clock (H.264 + AAC, 1 s):
#              mvhd, tkhd and mdhd dates in both tracks, udta make and
#              model. The dates hold local time, as GoPro firmware writes it.
#   iphone.JPG an iPhone 6 photo: IFD0/ExifIFD dates with sub-seconds and
#              zone offsets, GPS date and time (UTC), XMP dates.
#   iphone.MOV an iPhone 6 clip (H.264, 1 s): QuickTime dates in UTC, and
#              the Keys CreationDate with its zone, as iPhones write it.
#
# The HEIC fixture is testdata/heic/20261204_032517000_iOS.heic.
set -e
apk add --no-cache -q exiftool ffmpeg
cd /out
tmp=$(mktemp -d)
ffmpeg -nostdin -v error -f lavfi -i "testsrc=s=400x300" -frames:v 1 -q:v 5 "$tmp/thumb.jpg"
ffmpeg -nostdin -v error -f lavfi -i "testsrc=s=160x120" -frames:v 1 -q:v 8 "$tmp/ifd1.jpg"
ffmpeg -nostdin -v error -f lavfi -i "testsrc=s=400x300" -frames:v 1 -q:v 5 gopro.JPG
ffmpeg -nostdin -v error -f lavfi -i "testsrc2=s=300x400" -frames:v 1 -q:v 5 iphone.JPG
ffmpeg -nostdin -v error -f lavfi -i "testsrc=s=320x240:d=1:r=30" -f lavfi -i "sine=d=1" \
	-c:v libx264 -preset veryfast -pix_fmt yuv420p -c:a aac -b:a 32k -t 1 -map_metadata -1 gopro.MP4
ffmpeg -nostdin -v error -f lavfi -i "testsrc2=s=320x240:d=1:r=30" \
	-c:v libx264 -preset veryfast -pix_fmt yuv420p -t 1 -map_metadata -1 -f mov iphone.MOV

exiftool -q -overwrite_original -Make=GoPro '-Model=HERO3+ Black Edition' -Software=HD3.11.03.03 \
	'-DateTimeOriginal=2010:01:21 10:05:33' '-CreateDate=2010:01:21 10:05:33' '-ModifyDate=2010:01:21 10:05:33' \
	-ExposureTime=1/240 -FNumber=2.8 -ISO=100 -FocalLength=2.8 \
	"-ThumbnailImage<=$tmp/ifd1.jpg" gopro.JPG
exiftool -q -overwrite_original -Make=Apple '-Model=iPhone 6' -Software=8.3 \
	'-DateTimeOriginal=2015:06:18 14:22:01' '-CreateDate=2015:06:18 14:22:01' '-ModifyDate=2015:06:18 14:22:01' \
	-SubSecTimeOriginal=123 -SubSecTimeDigitized=123 \
	-OffsetTime=-07:00 -OffsetTimeOriginal=-07:00 -OffsetTimeDigitized=-07:00 \
	-GPSDateStamp=2015:06:18 -GPSTimeStamp=21:22:00 \
	'-XMP-xmp:CreateDate=2015:06:18 14:22:01.123-07:00' '-XMP-photoshop:DateCreated=2015:06:18 14:22:01.123-07:00' \
	'-LensModel=iPhone 6 back camera 4.15mm f/2.2' iphone.JPG
exiftool -q -overwrite_original \
	'-QuickTime:CreateDate=2010:01:21 10:06:00' '-QuickTime:ModifyDate=2010:01:21 10:06:00' \
	'-QuickTime:TrackCreateDate=2010:01:21 10:06:00' '-QuickTime:TrackModifyDate=2010:01:21 10:06:00' \
	'-QuickTime:MediaCreateDate=2010:01:21 10:06:00' '-QuickTime:MediaModifyDate=2010:01:21 10:06:00' \
	-UserData:Make=GoPro '-UserData:Model=HERO3+ Black Edition' gopro.MP4
exiftool -q -overwrite_original \
	'-QuickTime:CreateDate=2015:06:18 21:30:00' '-QuickTime:ModifyDate=2015:06:18 21:30:00' \
	'-QuickTime:TrackCreateDate=2015:06:18 21:30:00' '-QuickTime:TrackModifyDate=2015:06:18 21:30:00' \
	'-QuickTime:MediaCreateDate=2015:06:18 21:30:00' '-QuickTime:MediaModifyDate=2015:06:18 21:30:00' \
	'-Keys:CreationDate=2015:06:18 14:30:00-07:00' -Keys:Make=Apple '-Keys:Model=iPhone 6' -Keys:Software=8.3 iphone.MOV
rm -r "$tmp"
chown "$(stat -c %u:%g make.sh)" gopro.JPG gopro.MP4 iphone.JPG iphone.MOV
