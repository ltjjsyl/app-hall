export type BrowserStatus = 'IDLE' | 'AGENT_ACTIVE' | 'NEEDS_YOU' | 'USER_TAKEOVER';

export type ViewportMode = 'mobile' | 'desktop';

export interface FocusedInputMetadata {
  tagName: string;
  inputType: 'text' | 'email' | 'password' | 'tel' | 'url' | 'number' | 'search' | 'otp';
  autocomplete?: string;
  placeholder?: string;
  rect: {
    x: number;
    y: number;
    width: number;
    height: number;
  };
}

export interface BrowserSessionSummary {
  browserId: string;
  accountId: string;
  agentName: string;
  machineName: string;
  isHosted: boolean;
  status: BrowserStatus;
  takeoverReason?: string;
  oneTimeFillPublicKey?: string;
  currentUrl: string;
  currentTitle: string;
  canGoBack: boolean;
  canGoForward: boolean;
  viewportMode: ViewportMode;
  viewportWidth: number;
  viewportHeight: number;
  useMyNetwork: boolean;
  signedInDomains: string[];
  thumbnailDataUrl?: string;
  focusedInput: FocusedInputMetadata | null;
  lastActiveAt: number;
}

export interface SerializedCookie {
  name: string;
  value: string;
  domain: string;
  path: string;
  expires: number;
  httpOnly: boolean;
  secure: boolean;
  sameSite?: 'Strict' | 'Lax' | 'None';
}

export interface OriginStorageSnapshot {
  origin: string;
  localStorage: Record<string, string>;
}

export interface PortableAuthProfile {
  exportedAt: number;
  sourceBrowserId: string;
  cookies: SerializedCookie[];
  origins: OriginStorageSnapshot[];
}

export interface WrappedAmkEnvelope {
  senderPublicKey: string;
  sealedBox: string;
}

export interface OneTimeFillEnvelope {
  senderPublicKey: string;
  targetPublicKey: string;
  sealedBox: string;
}

export interface FillCredentials {
  username: string;
  password: string;
  otp?: string;
  autoSubmit: boolean;
  timestamp: number;
}

export interface EncryptedVaultRecord {
  accountId: string;
  version: number;
  sealedProfileB64: string;
  signedInDomains: string[];
  updatedAt: number;
  updatedByBrowserId: string;
}

export interface PushNotificationEvent {
  id: string;
  accountId: string;
  browserId: string;
  agentName: string;
  title: string;
  body: string;
  interruptionLevel: 'time-sensitive' | 'active';
  currentUrl: string;
  thumbnailDataUrl?: string;
  createdAt: number;
}

// WebSocket Wire Messages
export type RelayMessage =
  | {
      type: 'browser:list';
      browsers: BrowserSessionSummary[];
      phoneNetworkConnected: boolean;
    }
  | {
      type: 'browser:state_update';
      browser: BrowserSessionSummary;
    }
  | {
      type: 'browser:removed';
      browserId: string;
    }
  | {
      type: 'screencast:subscribe';
      browserId: string;
    }
  | {
      type: 'screencast:unsubscribe';
      browserId: string;
    }
  | {
      type: 'screencast:frame';
      browserId: string;
      sessionId: number;
      dataB64: string;
      format: 'jpeg' | 'webp';
      viewportWidth: number;
      viewportHeight: number;
      timestamp: number;
    }
  | {
      type: 'input:touch';
      browserId: string;
      action: 'tap' | 'scroll' | 'longPress';
      x: number;
      y: number;
      deltaX?: number;
      deltaY?: number;
    }
  | {
      type: 'input:text';
      browserId: string;
      text: string;
      submit?: boolean;
    }
  | {
      type: 'input:key';
      browserId: string;
      key: 'Enter' | 'Backspace' | 'Tab' | 'Escape';
    }
  | {
      type: 'input:navigate';
      browserId: string;
      action: 'goto' | 'back' | 'forward' | 'reload';
      url?: string;
    }
  | {
      type: 'input:set_viewport';
      browserId: string;
      mode: ViewportMode;
      width?: number;
      height?: number;
    }
  | {
      type: 'autofill:one_time_fill';
      browserId: string;
      envelope: OneTimeFillEnvelope;
    }
  | {
      type: 'autofill:result';
      browserId: string;
      ok: boolean;
      filledFields: string[];
      error?: string;
    }
  | {
      type: 'takeover:request';
      browserId: string;
      reason: string;
      oneTimeFillPublicKey: string;
      thumbnailDataUrl?: string;
    }
  | {
      type: 'takeover:claim';
      browserId: string;
    }
  | {
      type: 'takeover:hand_back';
      browserId: string;
    }
  | {
      type: 'profile:updated_notify';
      accountId: string;
      version: number;
      sourceBrowserId: string;
      signedInDomains: string[];
    }
  | {
      type: 'network:set_use_my_network';
      browserId: string;
      enabled: boolean;
    }
  | {
      type: 'push:notification';
      notification: PushNotificationEvent;
    }
  | {
      type: 'tunnel:open';
      browserId: string;
      streamId: string;
      host: string;
      port: number;
    }
  | {
      type: 'tunnel:opened';
      browserId: string;
      streamId: string;
      ok: boolean;
      resolvedAddress?: string;
      error?: string;
    }
  | {
      type: 'tunnel:data';
      browserId: string;
      streamId: string;
      direction: 'to_phone' | 'to_browser';
      chunkB64: string;
    }
  | {
      type: 'tunnel:close';
      browserId: string;
      streamId: string;
      reason?: string;
    };
