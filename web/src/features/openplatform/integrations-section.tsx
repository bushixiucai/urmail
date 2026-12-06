import { PluginsSection } from "./plugins-section";
import { WebhooksSection } from "./webhooks-section";

export function IntegrationsSection() {
  return (
    <div className="space-y-6">
      <WebhooksSection />
      <PluginsSection />
    </div>
  );
}
