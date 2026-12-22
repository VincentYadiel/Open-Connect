# Servidores de prueba para los destinos de los respaldos: SFTP (sshd), FTP (vsftpd) y
# SMB (Samba), con el usuario «prueba». Solo para e2e/backup/run.sh.
FROM debian:bookworm-slim
RUN apt-get update \
 && apt-get install -y --no-install-recommends openssh-server vsftpd samba \
 && rm -rf /var/lib/apt/lists/* \
 && useradd -m -s /bin/bash prueba \
 && echo 'prueba:clave-de-prueba' | chpasswd \
 && (printf 'clave-de-prueba\nclave-de-prueba\n' | smbpasswd -a -s prueba) \
 && mkdir -p /run/sshd /var/run/vsftpd/empty /srv/smb && chown prueba /srv/smb
RUN printf 'listen=YES\nlisten_port=2121\nlocal_enable=YES\nwrite_enable=YES\nchroot_local_user=NO\npasv_enable=YES\npasv_min_port=30000\npasv_max_port=30009\npasv_address=127.0.0.1\nseccomp_sandbox=NO\n' > /etc/vsftpd.conf \
 && printf '[global]\nsmb ports = 4445\nserver min protocol = SMB2\nmap to guest = never\n[respaldos]\npath = /srv/smb\nread only = no\nvalid users = prueba\n' > /etc/samba/smb.conf
CMD /usr/sbin/sshd -p 2222 && /usr/sbin/vsftpd /etc/vsftpd.conf & /usr/sbin/smbd --foreground --no-process-group
