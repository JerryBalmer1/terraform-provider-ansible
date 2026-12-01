# Minimal SSH target: sshd plus python3, one login user whose authorized_keys
# comes from the AUTHORIZED_KEYS environment variable at start.
ARG BASE_IMAGE=ubuntu:24.04
FROM ${BASE_IMAGE}

ARG SSH_USER=ansible

RUN apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends openssh-server python3 sudo \
 && rm -rf /var/lib/apt/lists/* \
 && mkdir -p /run/sshd \
 && useradd -m -s /bin/bash "${SSH_USER}" \
 && echo "${SSH_USER} ALL=(ALL) NOPASSWD:ALL" > "/etc/sudoers.d/${SSH_USER}" \
 && chmod 0440 "/etc/sudoers.d/${SSH_USER}" \
 && sed -i 's/^#\?PasswordAuthentication .*/PasswordAuthentication no/' /etc/ssh/sshd_config

ENV SSH_USER=${SSH_USER}
COPY entrypoint.sh /usr/local/bin/entrypoint.sh
RUN chmod 0755 /usr/local/bin/entrypoint.sh

EXPOSE 22
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
