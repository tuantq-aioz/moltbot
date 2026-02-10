# rclone mount as a systemd user service

Run the rclone S3 mount under systemd so it can start on login and be managed with `systemctl --user`.  
rclone runs in **foreground** (no `--daemon`); systemd keeps the process running and restarts it on failure.

## Setup

1. **Create env file with your credentials**

   ```bash
   mkdir -p ~/.config/rclone
   cp systemd/rclone-mount.env.example ~/.config/rclone/mount.env
   chmod 600 ~/.config/rclone/mount.env
   # Edit and set your real keys:
   nano ~/.config/rclone/mount.env
   ```

2. **Install the user service**

   ```bash
   mkdir -p ~/.config/systemd/user
   cp systemd/rclone-mount.service ~/.config/systemd/user/
   systemctl --user daemon-reload
   ```

3. **Enable and start**

   ```bash
   systemctl --user enable --now rclone-mount.service
   ```

## Commands

- **Status:** `systemctl --user status rclone-mount.service`
- **Stop:** `systemctl --user stop rclone-mount.service`
- **Start:** `systemctl --user start rclone-mount.service`
- **Logs:** `journalctl --user -u rclone-mount.service -f`

Mount point: `~/tuan-rclone` (created automatically by the service).
