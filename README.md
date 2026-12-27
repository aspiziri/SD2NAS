# SD2NAS

SD2NAS imports SD cards onto an Unraid NAS as soon as they are inserted. It copies new photos and videos into a staging folder, skips anything already imported or archived, and tells you when the card is safe to format. A phone-friendly web UI then lets you merge, rename, cull and promote staging folders into the archive. The design is in [docs/PLAN.md](docs/PLAN.md).

## Install on Unraid

Docker → Template repositories: add `https://github.com/aspiziri/SD2NAS`, then Add Container → SD2NAS.

Or download the template directly, then Add Container → Template → `SD2NAS`:

```
curl -fsSL https://raw.githubusercontent.com/aspiziri/SD2NAS/main/deploy/unraid/sd2nas.xml -o /boot/config/plugins/dockerMan/templates-user/my-SD2NAS.xml
```

Paths:

- `/cards` = `/mnt/disks` (RW/Slave), where Unassigned Devices mounts cards.
- `/photos` = your photos share. It holds `Archive/`; SD2NAS creates `Staging/` and `Management/SD2NAS/` next to it.
- `/config` = appdata on an exclusive share, or a pool path such as `/mnt/<pool>/appdata/sd2nas`.
- `/cards/onedrive` = optional, only for the [OneDrive camera roll](#onedrive-camera-roll).

`TZ` comes from Unraid. After starting, open `http://<unraid-ip>:<port>/healthz` to check the time zone, user and mounts.

## Card script

The script runs when Unassigned Devices mounts a card. It imports the card, unmounts it and sends an Unraid notification.

1. Install **Unassigned Devices** and **Unassigned Devices Plus** from Community Apps.
2. Install the script:

   ```
   curl -fsSL https://raw.githubusercontent.com/aspiziri/SD2NAS/main/deploy/unassigned-devices.sh -o /boot/config/plugins/unassigned.devices/sd2nas.sh
   ```

3. Tell it where SD2NAS listens. Change `4040` to the container's host port, the left-hand number in Docker's port mapping (`4040->8080` means 4040):

   ```
   echo 'SD2NAS_URL=http://localhost:4040' > /boot/config/plugins/unassigned.devices/sd2nas.cfg
   ```

   Check it: `. /boot/config/plugins/unassigned.devices/sd2nas.cfg; curl -sS "$SD2NAS_URL/healthz"` prints SD2NAS's health text.

4. Insert a card into **each slot** of the reader once. In Main → Unassigned Devices, open that slot's settings and set:
   - **Automount** on;
   - **Read Only** on;
   - **Share** off;
   - **Enable Device Script** and **Run Device Script File in the background** on;
   - replace everything in **Device Script content** with these two lines, then Save:

     ```
     #!/bin/bash
     exec bash /boot/config/plugins/unassigned.devices/sd2nas.sh
     ```

   Unassigned Devices names each slot's script file after the device and doesn't let you change its path, so this wrapper hands the card to `sd2nas.sh`. Its settings are per slot, so repeat this for every slot. Updating `sd2nas.sh` updates every slot.
5. Insert a card. You get `<card>: N new, M already known. Card safe to format.` and the card is unmounted.

## Optional password (`SD2NAS_TOKEN`)

Without a password, anyone who can reach SD2NAS's port can use it. To set one, generate it and add it to `sd2nas.cfg`, so the card script sends it too:

```
TOKEN=$(openssl rand -hex 24); echo "$TOKEN"
printf "\nSD2NAS_TOKEN='%s'\n" "$TOKEN" >> /boot/config/plugins/unassigned.devices/sd2nas.cfg
```

The leading `\n` keeps the line off the end of a cfg that has no final newline, and the single quotes keep bash from reading anything into the value. A password you pick yourself may use only letters, digits and `. _ ~ + / = -`, or SD2NAS refuses to start and logs `SD2NAS_TOKEN may use only letters, digits and . _ ~ + / = -`.

Then give the container the same value: Docker → SD2NAS → Edit. A new install has the **Password (SD2NAS_TOKEN)** field in Advanced View. An existing container needs **Add another Path, Port, Variable…** → Variable, with Key `SD2NAS_TOKEN` and Value the printed password.

- The web UI asks for the password once per browser (the home-screen app on iOS asks once too). Settings → This device → Sign out forgets it.
- `/healthz` stays open.
- Changing the password signs every browser out.

## Settings

Open the web UI's Settings page to change the day cutoff, verification, free-space reserve, staging warning, archive scan time, backup folder and skip list, the time of the daily stale-staging notice, and whether SD2NAS may change the archive ("Let SD2NAS change the archive", off by default: it lets the Folder/date mismatch check rename folders and shift one camera's capture dates inside its files (Shift times, when a camera's clock was wrong: the originals wait in `Management/SD2NAS/Quarantine/` until you purge them, and the change's free space must fit above the free-space reserve), the GPS clock mismatch check do the same Shift times for a camera whose clock disagreed with GPS, the Bad capture dates check set a photo's or video's capture date inside the file (Set date: one file, or several from one folder moved by the same amount; a photo with no date gets the date you give written into it, several a second apart in name order; RAW files are left alone), and the Old file names check rename the files in one folder at a time, each change revertible from the check's Fixed tab and logged in `Management/SD2NAS/Changes/`; Old file names also has its own "Show the Rename buttons" setting, off until you have looked over its dry-run report). It replaces the terminal `curl`, which still works as a fallback (the `Authorization` header is needed only if you set a password):

```
. /boot/config/plugins/unassigned.devices/sd2nas.cfg
curl -s -X PUT -H "Authorization: Bearer $SD2NAS_TOKEN" -H 'X-SD2NAS: 1' -H 'Content-Type: application/json' "$SD2NAS_URL/api/settings" -d '{"archive_skip":"Output/, CaptureOne/, *.cosessiondb, Exports/"}'
```

## Notifications

- Settings → Notification Settings: enable your agent (Pushover, ntfy, Telegram...) and tick **Agents** for **Notices, Warnings and Alerts**. Successful imports are Notices.
- SD2NAS's own notices (stale staging folders after 09:00 container time, a failed nightly backup, files missing from the archive) are delivered after each card and by a **User Scripts** entry. In Community Apps → User Scripts, add a new script named `SD2NAS notices` with this content, on the schedule **Hourly**:

  ```
  #!/bin/bash
  ACTION=NOTIFY bash /boot/config/plugins/unassigned.devices/sd2nas.sh
  ```

- Without User Scripts, create `/boot/config/plugins/dynamix/sd2nas.cron` containing the line below, then run `update_cron`:

  ```
  0 * * * * ACTION=NOTIFY bash /boot/config/plugins/unassigned.devices/sd2nas.sh >/dev/null 2>&1
  ```

- To see what is waiting: `. /boot/config/plugins/unassigned.devices/sd2nas.cfg; curl -s -H "Authorization: Bearer $SD2NAS_TOKEN" "$SD2NAS_URL/api/notifications"` (the header is needed only if you set a password).

## OneDrive camera roll

A nightly script treats the OneDrive camera roll like a card that is never formatted. The phone keeps backing up to OneDrive as before. Each night the script downloads the photos of the last 30 days with rclone into a landing folder, imports that folder through SD2NAS, and sends `OneDrive: N new, M already known.` as a notification. Photos SD2NAS already has in staging, the archive or culled count as known, and checking them is cheap.

**It never deletes anything from OneDrive.** It only runs `rclone copy`, and the read-only sign-in below makes Microsoft refuse deletes anyway.

### Sign rclone in to OneDrive

Install the **rclone** plugin from Community Apps. Unraid has no browser, so sign in with rclone's headless flow:

1. In the Unraid terminal, run `rclone config`, then `n` (new remote), name `onedrive`, type `onedrive`. Leave `client_id` and `client_secret` blank, and pick region `global`.
2. Answer `y` to **Edit advanced config** and set `access_scopes` to the read-only `Files.Read Files.Read.All Sites.Read.All offline_access`. Accept the other defaults.
3. Answer **No** to **Use web browser to automatically authenticate**. On a PC with a browser and rclone installed, run the `rclone authorize "onedrive" "..."` command rclone prints, sign in, and paste the token it prints back into the Unraid terminal.
4. Choose **OneDrive Personal** and the drive.
5. Check it: `rclone lsd "onedrive:Pictures"` lists the folders, including `Camera Roll`.

- The plugin keeps rclone's config on the flash drive; `rclone config file` prints where. The file grants access to your OneDrive, so don't export the flash share over SMB.
- rclone renews the sign-in itself. It only lapses after about 90 days unused, which a nightly run prevents. If it does lapse, the script's alert says to run `rclone config reconnect onedrive:`, which uses the same headless flow.

### Map the landing folder

The script downloads into `/mnt/user/photos/Management/OneDrive` on the host. SD2NAS imports only folders inside `/cards`, so map it there: Docker → SD2NAS → Edit, and set **OneDrive landing folder** to `/mnt/user/photos/Management/OneDrive`. An existing container needs **Add another Path, Port, Variable…** → Path, with Container Path `/cards/onedrive`, Host Path `/mnt/user/photos/Management/OneDrive` and Access Mode Read Only.

- The landing folder must be on a share. `/mnt/disks` lives in RAM and only holds Unassigned Devices' mount points.
- A symlink under `/mnt/disks` doesn't work: SD2NAS resolves it to a folder outside `/cards` and refuses it.
- Docker creates an empty `/mnt/disks/onedrive` folder on the host for the mapping. Leave it alone, and don't give a card the label `onedrive`.

### Install and schedule the script

```
curl -fsSL https://raw.githubusercontent.com/aspiziri/SD2NAS/main/deploy/onedrive.sh -o /boot/config/plugins/unassigned.devices/sd2nas-onedrive.sh
```

It reads `SD2NAS_URL` and `SD2NAS_TOKEN` from the card script's `sd2nas.cfg` (set that up as in [Card script](#card-script) step 3). Try it first: `--dry-run` prints what it would download and import and changes nothing.

```
bash /boot/config/plugins/unassigned.devices/sd2nas-onedrive.sh --dry-run
```

Then in Community Apps → User Scripts, add a new script named `SD2NAS OneDrive` with this content, on a **Custom** schedule such as `0 3 * * *` (03:00):

```
#!/bin/bash
bash /boot/config/plugins/unassigned.devices/sd2nas-onedrive.sh
```

The first run imports everything already in the landing folder and can take a while; run it once by hand with **Run Script**. Its output is in the User Scripts log and in `grep sd2nas /var/log/syslog`.

To change a default, add the setting to `sd2nas.cfg`:

| Setting | Default | |
| --- | --- | --- |
| `ONEDRIVE_REMOTE` | `onedrive:Pictures/Camera Roll` | rclone remote and folder |
| `ONEDRIVE_LANDING` | `/mnt/user/photos/Management/OneDrive` | host folder rclone copies into |
| `ONEDRIVE_MAX_AGE` | `30d` | download only files newer than this |
| `ONEDRIVE_CARD` | `/cards/onedrive` | the landing folder inside the container |
| `ONEDRIVE_LABEL` | `OneDrive` | the card name in SD2NAS and the notifications |
| `ONEDRIVE_STALE_DAYS` | `7` | alert when no run has fully succeeded for this many days |

Values with spaces need single quotes: `ONEDRIVE_REMOTE='onedrive:Pictures/Camera Roll'`.

The script alerts when rclone fails (with the reconnect command when the sign-in has lapsed), when SD2NAS doesn't answer or refuses or fails the import, and when no run has fully succeeded for `ONEDRIVE_STALE_DAYS` days. Act on that last one before photos age past `ONEDRIVE_MAX_AGE`: older photos are never downloaded.

The landing folder keeps every photo it downloads. The script has a step that deletes local copies older than `ONEDRIVE_TRIM_DAYS` (35) from the landing folder only, never from OneDrive, and only after a run that fully succeeded; it is commented out for now. Keep `ONEDRIVE_TRIM_DAYS` above `ONEDRIVE_MAX_AGE`, or rclone downloads the trimmed photos again.

## Without the host script (card poller)

Set the template's **Card poller** to `true` (`SD2NAS_POLL_CARDS`).

- It imports cards mounted after the container starts. A card needs a `DCIM/` or `PRIVATE/` folder and must stay mounted for 10 s.
- Whatever was mounted at startup is never imported.
- It can't unmount the card or send Unraid notifications, so check the web UI.

## Updating

- `:latest` follows releases and is what the template installs. `:edge` follows `main`, with changes before they are released. To switch, edit the container and change Repository to `ghcr.io/aspiziri/sd2nas:latest` or `ghcr.io/aspiziri/sd2nas:edge`. Existing installs keep the repository they saved.
- Docker → Check for Updates → Apply Update. This restarts the container, so wait for running imports, promotes and archive scans first.
- Re-run the script `curl` above when the release notes say the script changed. `sd2nas.cfg` keeps your settings.
- Existing installs: edit the container → Advanced View → Extra Parameters: `--restart=unless-stopped`.
- Before an update that upgrades the catalog (the release notes say so), back it up: stop the container first, then copy `sd2nas.db` from appdata, and `sd2nas.db-wal` with it if it is there. While SD2NAS runs, recent changes can be in `sd2nas.db-wal`, so a copy of `sd2nas.db` alone may be incomplete.
- Downgrading is not supported: an older SD2NAS refuses a newer catalog. To go back, stop the container and restore `catalog-YYYY-MM-DD.db` from `Management/SD2NAS` into appdata as `sd2nas.db`.

## Troubleshooting

- `grep sd2nas /var/log/syslog`: the script logs every result there.
- Open `/healthz`.
- A container that exits with code 3 found another SD2NAS using the same appdata folder. The log line names it:
  `/config is in use by another SD2NAS (pid ... on ... since ...); stop it first`.
  With `--restart=unless-stopped`, Docker keeps restarting that container and the line repeats. That is harmless, but stop the duplicate container.
- An import can be started by hand (replace `MYCARD` with the card's folder name under `/mnt/disks`; the `Authorization` header is needed only if you set a password):

  ```
  . /boot/config/plugins/unassigned.devices/sd2nas.cfg
  curl -s -X POST -H "Authorization: Bearer $SD2NAS_TOKEN" -H 'X-SD2NAS: 1' -H 'Content-Type: application/json' "$SD2NAS_URL/api/ingest?wait=1&format=text" -d '{"path":"/cards/MYCARD"}'
  ```

## Development

See [docs/PLAN.md](docs/PLAN.md) section 14. In short:

```
go run ./cmd/sd2nas --cards ./testdata/cards --photos ./tmp/photos --config ./tmp/config
```

and `npm run dev` in `web/`.
