import { create } from 'zustand';
import { wailsapp } from '../../wailsjs/go/models';
import * as App from '../../wailsjs/go/wailsapp/App';
import { useJobStore } from './jobStore';

interface ConfigState {
  // Data
  config: wailsapp.ConfigDTO | null;
  appInfo: wailsapp.AppInfoDTO | null;
  credentialSource: wailsapp.CredentialSourceDTO | null;

  // Connection state
  connectionStatus: 'unknown' | 'testing' | 'connected' | 'failed';
  connectionEmail: string | null;
  workspaceId: string | null;
  workspaceName: string | null;
  connectionError: string | null;
  lastConnectionTest: Date | null;

  // Loading states
  isLoading: boolean;
  isSaving: boolean;

  // Actions
  fetchConfig: () => Promise<void>;
  fetchAppInfo: () => Promise<void>;
  fetchCredentialSource: () => Promise<void>;
  updateConfig: (updates: Partial<wailsapp.ConfigDTO>) => void;
  saveConfig: () => Promise<void>;
  // Waits for the last save to end. Resolves to null, or to why no run may start:
  // the backend did not take the settings on screen and would run with others.
  waitForSave: () => Promise<string | null>;
  clearSavedAPIKey: () => Promise<wailsapp.ClearSavedAPIKeyResultDTO>;
  loadConfigFromFile: (path: string) => Promise<void>;
  testConnection: () => Promise<void>;

  // Internal. Ends with the last save, and never rejects: null when the backend
  // took the settings, written to disk or not, else why it refused them.
  _lastSave: Promise<string | null>;
}

// The one guard for every path that can change the API key on screen: a typed
// key, a cleared saved token, and every read of the backend's settings, which
// also ends an edit of the key that was never applied. A different key is a
// different account — see syncCatalogsToAPIKey, which owns the comparison
// because the key the catalogs answer for is the store's to remember, not this
// one's.
const syncCatalogsToAPIKey = (nextAPIKey: string) => {
  useJobStore.getState().syncCatalogsToAPIKey(nextAPIKey);
};

export const useConfigStore = create<ConfigState>((set, get) => ({
  // Initial state
  config: null,
  appInfo: null,
  credentialSource: null,
  connectionStatus: 'unknown',
  connectionEmail: null,
  workspaceId: null,
  workspaceName: null,
  connectionError: null,
  lastConnectionTest: null,
  isLoading: false,
  isSaving: false,
  _lastSave: Promise.resolve(null),

  fetchConfig: async () => {
    set({ isLoading: true });
    try {
      const [config, credentialSource] = await Promise.all([
        App.GetConfig(),
        App.GetCredentialSource(),
      ]);
      syncCatalogsToAPIKey(config.apiKey || '');
      set({ config, credentialSource, isLoading: false, _lastSave: Promise.resolve(null) });
    } catch {
      set({ isLoading: false });
    }
  },

  fetchAppInfo: async () => {
    try {
      const appInfo = await App.GetAppInfo();
      set({ appInfo });
    } catch (err) {
      console.error('Failed to fetch app info:', err);
    }
  },

  fetchCredentialSource: async () => {
    try {
      const credentialSource = await App.GetCredentialSource();
      set({ credentialSource });
    } catch (err) {
      console.error('Failed to fetch credential source:', err);
    }
  },

  updateConfig: (updates) => {
    const { config, credentialSource } = get();
    if (!config) return;

    // Create a new config with updates
    const newConfig = new wailsapp.ConfigDTO({
      ...config,
      ...updates,
    });

    const stateUpdates: Partial<ConfigState> = { config: newConfig };
    if (Object.prototype.hasOwnProperty.call(updates, 'apiKey')) {
      const nextAPIKey = updates.apiKey || '';
      syncCatalogsToAPIKey(nextAPIKey);
      stateUpdates.credentialSource = new wailsapp.CredentialSourceDTO({
        ...(credentialSource || {}),
        source: nextAPIKey ? 'direct-input' : '',
        label: nextAPIKey ? 'Direct input' : 'Not configured',
        detail: nextAPIKey
          ? 'Current value has not been saved to the token file.'
          : 'No API key is currently active.',
        warning: credentialSource?.legacyConfigPresent
          ? 'A legacy apiconfig file still contains an API key; the GUI is not using it as the active source.'
          : '',
        hasApiKey: Boolean(nextAPIKey),
      });
    }

    set(stateUpdates);
  },

  saveConfig: () => {
    const { config } = get();
    if (!config) return Promise.resolve();

    set({ isSaving: true });
    let applied = false;
    const save = (async () => {
      try {
        await App.UpdateConfig(config);
        applied = true;
        await App.SaveConfig();
        await get().fetchCredentialSource();
      } finally {
        set({ isSaving: false });
      }
    })();
    set({
      _lastSave: save.then(
        () => null,
        (err) => applied ? null : err instanceof Error ? err.message : String(err),
      ),
    });
    return save;
  },

  waitForSave: async () => {
    const refusal = await get()._lastSave;
    return refusal && `The run was not started because the settings were not accepted: ${refusal}. ` +
      'Correct this, leave the settings field to apply it, then start the run again.';
  },

  clearSavedAPIKey: async () => {
    set({ isSaving: true });
    try {
      const result = await App.ClearSavedAPIKey();
      const config = await App.GetConfig();
      syncCatalogsToAPIKey(config.apiKey || '');
      set({
        config,
        credentialSource: result.credentialSource,
        connectionStatus: 'unknown',
        connectionEmail: null,
        workspaceId: null,
        workspaceName: null,
        connectionError: null,
        isSaving: false,
        _lastSave: Promise.resolve(null),
      });
      return result;
    } catch (err) {
      set({ isSaving: false });
      throw err;
    }
  },

  loadConfigFromFile: async (path: string) => {
    set({ isLoading: true });
    try {
      await App.LoadConfigFromPath(path);
      // The file holds no API key and the backend keeps the one in use. Reading
      // the settings back shows that one again, over a typed key not yet applied.
      await get().fetchConfig();
    } catch (err) {
      set({ isLoading: false });
      throw err;
    }
  },

  testConnection: async () => {
    set({
      connectionStatus: 'testing',
      connectionError: null,
    });

    try {
      // First update the config in Go
      const { config } = get();
      if (config) {
        await App.UpdateConfig(config);
      }

      // TestConnection returns result directly (synchronous call)
      const result = await App.TestConnection();

      if (result.success) {
        set({
          connectionStatus: 'connected',
          connectionEmail: result.email || null,
          workspaceId: result.workspaceId || null,
          workspaceName: result.workspaceName || null,
          connectionError: null,
          lastConnectionTest: new Date(),
        });
      } else {
        set({
          connectionStatus: 'failed',
          connectionEmail: null,
          workspaceId: null,
          workspaceName: null,
          connectionError: result.error || 'Connection failed',
          lastConnectionTest: new Date(),
        });
      }
    } catch (err) {
      set({
        connectionStatus: 'failed',
        connectionError: err instanceof Error ? err.message : String(err),
        lastConnectionTest: new Date(),
      });
    }
  },
}));
