/** One line to paste into the VPS: lets the dashboard's key in and allows Docker, logs and service control. */
export function guestCommand(publicKey: string): string {
  const key = publicKey.trim()
  if (!/^ssh-ed25519 [A-Za-z0-9+/=]+( [\w@.-]+)?$/.test(key)) throw new Error('Public key không hợp lệ')
  return [
    '{ test -x /usr/sbin/sshd || sudo apt-get install -y openssh-server; }',
    'mkdir -p ~/.ssh', 'chmod 700 ~/.ssh', `echo '${key}' >> ~/.ssh/authorized_keys`, 'chmod 600 ~/.ssh/authorized_keys',
    'for g in docker systemd-journal; do if getent group $g >/dev/null; then sudo usermod -aG $g "$USER"; fi; done',
    `echo "$USER ALL=(root) NOPASSWD: /usr/bin/systemctl start *, /usr/bin/systemctl stop *, /usr/bin/systemctl restart *" | sudo tee /etc/sudoers.d/vps-control >/dev/null`,
    'sudo chmod 440 /etc/sudoers.d/vps-control', 'sudo visudo -c', 'echo XONG',
  ].join(' && ')
}
