import { useState } from "react";
import { useTranslation } from "react-i18next";

import { useVersion } from "@/api/hooks";
import { CopyableCode } from "@/components/shared/copyable-code";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { agentImage } from "@/lib/agent-image";
import { linuxInstallCommand } from "@/lib/agent-install";

/**
 * Every way to run a private-location agent, with this server's URL and the
 * freshly minted token filled in. Shown by the register wizard and by the
 * enrollment token dialog of the private locations page.
 */
export function AgentInstallOptions({ token }: { token: string }) {
  const { t } = useTranslation(["org"]);
  const [tab, setTab] = useState("docker-run");
  const serverUrl = window.location.origin;
  const { data: versionData } = useVersion();
  const { image, followsServer, pinnedImage } = agentImage(versionData?.version, serverUrl);
  // kubelet re-pulls `current` on every container restart only with Always.
  const pullPolicy = followsServer ? "\n          imagePullPolicy: Always" : "";
  const linux = linuxInstallCommand(serverUrl, token);

  // The agent exits 0 when the server asks it to upgrade: without a restart
  // policy that request stops the private location for good.
  const dockerRun = `docker run -d --name solidping-agent \\
  --restart unless-stopped \\
  -v agent-data:/data \\
  -e SP_NODE_ROLE=agent \\
  -e SP_AGENT_SERVER_URL=${serverUrl} \\
  -e SP_AGENT_ENROLLMENT_TOKEN=${token} \\
  ${image}`;

  const dockerCompose = `services:
  solidping-agent:
    image: ${image}
    restart: unless-stopped
    volumes:
      - agent-data:/data
    environment:
      SP_NODE_ROLE: agent
      SP_AGENT_SERVER_URL: ${serverUrl}
      SP_AGENT_ENROLLMENT_TOKEN: ${token}

volumes:
  agent-data:`;

  // A Docker restart policy restarts the agent on the image already on the
  // machine, so an upgrade request alone never brings a new version: this
  // timer pulls `current` and recreates the container when it changed.
  const dockerUpdater = `sudo tee /etc/systemd/system/solidping-agent-update.service >/dev/null <<'EOF'
[Unit]
Description=Pull and restart the SolidPing agent on a new image

[Service]
Type=oneshot
WorkingDirectory=/opt/solidping-agent
ExecStart=/usr/bin/docker compose pull
ExecStart=/usr/bin/docker compose up -d
EOF
sudo tee /etc/systemd/system/solidping-agent-update.timer >/dev/null <<'EOF'
[Unit]
Description=Check for a new SolidPing agent image

[Timer]
OnBootSec=5min
OnUnitActiveSec=15min

[Install]
WantedBy=timers.target
EOF
sudo systemctl daemon-reload
sudo systemctl enable --now solidping-agent-update.timer`;

  const kubernetes = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: solidping-agent
spec:
  replicas: 1
  selector:
    matchLabels: { app: solidping-agent }
  template:
    metadata:
      labels: { app: solidping-agent }
    spec:
      containers:
        - name: agent
          image: ${image}${pullPolicy}
          env:
            - name: SP_NODE_ROLE
              value: agent
            - name: SP_AGENT_SERVER_URL
              value: ${serverUrl}
            - name: SP_AGENT_ENROLLMENT_TOKEN
              value: ${token}
          volumeMounts:
            - name: agent-data
              mountPath: /data
      volumes:
        - name: agent-data
          persistentVolumeClaim:
            claimName: solidping-agent-data
---
apiVersion: v1
kind: PersistentVolumeClaim
metadata:
  name: solidping-agent-data
spec:
  accessModes: ["ReadWriteOnce"]
  resources:
    requests:
      storage: 1Gi`;

  return (
    <div className="min-w-0 space-y-4">
      {tab !== "linux" && (
        <p className="text-xs text-muted-foreground" data-testid="wizard-image-note">
          {followsServer
            ? t(
                "privateLocations.wizard.step3.imageFollows",
                "{{image}} is served by this server and always resolves to its version: when the server is upgraded, it asks the agent to restart on the new version. Kubernetes pulls it again on restart (imagePullPolicy: Always); with Docker, a restart reuses the local image, so add the updater shown in the docker compose tab. To pin this exact version instead, use {{pinned}}.",
                { image, pinned: pinnedImage },
              )
            : pinnedImage
              ? t(
                  "privateLocations.wizard.step3.imagePinned",
                  "{{image}} is this server's version. Change the tag when you upgrade the server.",
                  { image },
                )
              : t(
                  "privateLocations.wizard.step3.imageDev",
                  "This server is a development build with no published image of its own: the snippets use {{image}}.",
                  { image },
                )}
        </p>
      )}

      <div className="min-w-0">
        <Tabs value={tab} onValueChange={setTab}>
          <TabsList className="h-auto flex-wrap">
            <TabsTrigger value="docker-run" data-testid="wizard-tab-docker-run">
              docker run
            </TabsTrigger>
            <TabsTrigger value="docker-compose" data-testid="wizard-tab-docker-compose">
              docker compose
            </TabsTrigger>
            <TabsTrigger value="linux" data-testid="wizard-tab-linux">
              Linux
            </TabsTrigger>
            <TabsTrigger value="kubernetes" data-testid="wizard-tab-kubernetes">
              Kubernetes
            </TabsTrigger>
          </TabsList>
          <TabsContent value="docker-run">
            <CopyableCode secret code={dockerRun} data-testid="wizard-snippet-docker-run" />
            {followsServer && (
              <p
                className="mt-2 text-xs text-muted-foreground"
                data-testid="wizard-docker-run-upgrade-note"
              >
                {t(
                  "privateLocations.wizard.step3.dockerRunUpgradeNote",
                  "Docker restarts the agent on the image already on the machine, so it stays on its version when the server is upgraded. To follow the server on its own, use docker compose with the updater shown in that tab. Otherwise, pull the image and recreate the container after each server upgrade.",
                )}
              </p>
            )}
          </TabsContent>
          <TabsContent value="docker-compose" className="space-y-3">
            <CopyableCode secret code={dockerCompose} data-testid="wizard-snippet-docker-compose" />
            {followsServer && (
              <>
                <p className="text-xs text-muted-foreground">
                  {t(
                    "privateLocations.wizard.step3.dockerUpdaterNote",
                    "Docker restarts the agent on the image already on the machine. To follow server upgrades, install this timer: every 15 minutes it pulls the image and recreates the container when it changed. Replace /opt/solidping-agent with the folder of your docker-compose.yml.",
                  )}
                </p>
                <CopyableCode code={dockerUpdater} data-testid="wizard-snippet-docker-updater" />
              </>
            )}
          </TabsContent>
          <TabsContent value="linux" className="space-y-2">
            <p className="text-xs text-muted-foreground">
              {t(
                "privateLocations.wizard.step3.linuxNote",
                "Without Docker: installs the signed SolidPing package and runs it as a service (systemd or OpenRC), then waits until the agent is enrolled. Use a host that doesn't already run a SolidPing server.",
              )}
            </p>
            <CopyableCode secret code={linux} data-testid="wizard-snippet-linux" />
            <p className="text-xs text-muted-foreground" data-testid="wizard-linux-upgrade-note">
              {t(
                "privateLocations.wizard.step3.linuxUpgradeNote",
                "It installs the latest release, and does not follow the server's upgrades: upgrade the package with the system, then restart the service.",
              )}
            </p>
          </TabsContent>
          <TabsContent value="kubernetes">
            <p className="mb-2 text-xs text-muted-foreground">
              {t(
                "privateLocations.wizard.step3.k8sNote",
                "This first run persists the identity on a PVC, exactly like the docker run volume. For a no-persistent-volume setup, read the value out of the file the agent wrote (kubectl exec deploy/solidping-agent -- base64 -w0 /data/agent-keys.json) and store it as SP_AGENT_KEYS in a Secret. The agent never prints its private keys to the logs — see the docs link at the top of this card.",
              )}
            </p>
            <CopyableCode secret code={kubernetes} data-testid="wizard-snippet-kubernetes" />
          </TabsContent>
        </Tabs>
      </div>
    </div>
  );
}
