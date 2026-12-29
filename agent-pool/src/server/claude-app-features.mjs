// What the Claude app leaves off in its mode for gateways, until its configuration turns it on.
//
// Left out on purpose: `sshHostAllowlist`, since a session on an SSH host cannot reach a proxy on this computer;
// `modelPrefer1mContext`, which would hide the smaller context of every model; and settings that only restrict.
// The keys: https://claude.com/docs/third-party/claude-desktop/configuration.md

const FEATURES = {
  claudeAiImport: { enabled: true, exportEnabled: true },   // Settings, Import & export: an export of claude.ai, earlier sessions
  allowedEgressHosts: ['*'],                                // unset, the Claude tab opens no web page and installs nothing
  builtinBrowserEnabled: true,
  artifactsEnabled: true, artifactsDesignEnabled: true, artifactsSlidesEnabled: true, artifactsDesignSystemsEnabled: true,
  autoModeEnabled: true,                                    // unset, only Code offers it
  projectCoordinatorEnabled: true,
  iosSimulatorEnabled: true,                                // shown on a Mac with Xcode only
  isDesktopExtensionEnabled: true,                          // loads those that are installed already
};
export const NAMES = Object.keys(FEATURES);

// The name before 19.28495.0. The new one wins where both are set, and would lift a limit the user set under this one.
const EARLIER = { allowedEgressHosts: 'coworkEgressAllowedHosts' };

// Offered once: the app deletes keys itself, and one that is gone since then was the user's choice.
const news = (entry, offered) => NAMES.filter(name => !(name in entry || EARLIER[name] in entry || offered.includes(name)));

/** Our entry with the features it was not offered before. What the user set in the app's own window stays. */
export const withFeatures = (entry, connection, offered) => ({
  ...Object.fromEntries(news(entry, offered).map(name => [name, FEATURES[name]])), ...entry, ...connection,
});
export const lacksFeatures = (entry, offered) => news(entry, offered).length > 0;
