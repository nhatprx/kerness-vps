#!/bin/sh
# Runs as root inside a project, and puts one part of a file from the dashboard there:
#   sh -c ... sh FILE ID OFFSET SIZE last|more replace|keep WAITING
# The first one is empty, and only begins the file. The parts wait in the folder WAITING, so that nobody ever sees half a
# file. Only root can open it: in the folder of the file, a program of its user could exchange the part for a link.
set -eu
file=$1 offset=$3 size=$4 waiting=$7
folder=${file%/*}
folder=${folder:-/}
part=$waiting/$2
[ ! -d "$file" ] || exit 95
if [ "$size" = 0 ] && [ "$5" = more ]; then
  [ "$6" = replace ] || [ ! -e "$file" ] || exit 96
  mkdir -p "$waiting"
  chmod 700 "$waiting"
  # Of uploads that nobody has finished.
  find "$waiting" -type f -mmin +1440 -delete 2>/dev/null || true
  rm -f "$part"
  (umask 077 && : >"$part")
  exit 0
fi
# The answer to the last part was lost, so it comes again.
if [ "$5" = last ] && [ ! -e "$part" ] && [ -f "$file" ] && [ "$(stat -c %s "$file")" = "$((offset + size))" ]; then
  exit 0
fi
# A part that comes again after a lost connection takes the place of what has arrived of it. The one before may still be
# here and write too, also after the end. So each byte goes to its own place, where both write the same.
[ -f "$part" ] && [ "$(stat -c %s "$part")" -ge "$offset" ] || exit 97
truncate -s "$offset" "$part"
dd of="$part" bs=64K iflag=fullblock oflag=seek_bytes seek="$offset" conv=notrunc status=none
[ "$(stat -c %s "$part")" = "$((offset + size))" ] || exit 98
[ "$5" = last ] || exit 0
[ "$6" = replace ] || [ ! -e "$file" ] || exit 96
mkdir -p "$folder"
# It belongs to whom the rest of the folder belongs to, as an app there expects.
if [ -e "$file" ]; then
  chown --reference="$file" "$part" && chmod --reference="$file" "$part"
else
  chown --reference="$folder" "$part" && chmod 644 "$part"
fi
mv -fT "$part" "$file"
