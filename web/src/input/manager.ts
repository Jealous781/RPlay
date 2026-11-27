import {
  PSButton,
  TOUCHPAD_HEIGHT,
  TOUCHPAD_WIDTH,
  type ControlServerMessage,
  type ControllerProfile,
} from '../api/types';
import {
  createNeutralState,
  encodeInputFrame,
  type ControllerState,
  type TouchPoint,
} from './canonical';
import { GamepadPoller, type ConnectedGamepadInfo } from './gamepad';
import { DeviceMotionSource } from './motion';
import { parseGamepadIds } from './sdl_db';
import { formatVidPid, WebHIDManager, type WebHIDDeviceInfo } from './webhid';

export interface VibrationSettings {
  enabled: boolean;
  intensity: number; // 0..1
  deviceFallback: boolean;
}

export interface VibrationCapabilities {
  webhidCount: number;
  gamepadActuator: boolean;
  navigatorVibrate: boolean;
}

export interface InputManagerOptions {
  onFrame: (frame: Uint8Array, state: ControllerState) => void;
  onControllersChange?: (info: {
    gamepads: ConnectedGamepadInfo[];
    webhid: WebHIDDeviceInfo[];
  }) => void;
  enableKeyboard?: boolean;
  heartbeatMs?: number;
}

const DEFAULT_HEARTBEAT_MS = 50;
const VIBRATION_STORAGE_KEY = 'rplay_vibration_settings_v1';

function loadVibrationSettings(): VibrationSettings {
  if (typeof window === 'undefined') {
    return { enabled: true, intensity: 1, deviceFallback: true };
  }
  try {
    const raw = localStorage.getItem(VIBRATION_STORAGE_KEY);
    if (raw) {
      const parsed = JSON.parse(raw) as Partial<VibrationSettings>;
      const intensity =
        typeof parsed.intensity === 'number' && Number.isFinite(parsed.intensity)
          ? Math.max(0, Math.min(1, parsed.intensity))
          : 1;
      return {
        enabled: parsed.enabled !== false,
        intensity,
        deviceFallback: parsed.deviceFallback !== false,
      };
    }
  } catch {
    // Fallback to defaults
  }
  return { enabled: true, intensity: 1, deviceFallback: true };
}

const KEYBOARD_BUTTON_MAP: Record<string, number> = {
  ArrowUp: PSButton.DpadUp,
  ArrowDown: PSButton.DpadDown,
  ArrowLeft: PSButton.DpadLeft,
  ArrowRight: PSButton.DpadRight,
  KeyJ: PSButton.Square,
  KeyK: PSButton.Cross,
  KeyL: PSButton.Circle,
  KeyI: PSButton.Triangle,
  Enter: PSButton.Options,
  Escape: PSButton.PS,
  Space: PSButton.Touchpad,
  Backspace: PSButton.Share,
  KeyQ: PSButton.L1,
  KeyE: PSButton.R1,
  KeyU: PSButton.L2,
  KeyO: PSButton.R2,
};

function isEditableTarget(target: EventTarget | null): boolean {
  if (!target || typeof HTMLElement === 'undefined' || !(target instanceof HTMLElement)) {
    return false;
  }
  const tag = target.tagName;
  return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || target.isContentEditable;
}

function statesEqual(a: ControllerState, b: ControllerState): boolean {
  return (
    a.buttons === b.buttons &&
    a.lx === b.lx &&
    a.ly === b.ly &&
    a.rx === b.rx &&
    a.ry === b.ry &&
    a.l2 === b.l2 &&
    a.r2 === b.r2 &&
    a.hasImu === b.hasImu &&
    a.gyroX === b.gyroX &&
    a.gyroY === b.gyroY &&
    a.gyroZ === b.gyroZ &&
    a.accelX === b.accelX &&
    a.accelY === b.accelY &&
    a.accelZ === b.accelZ &&
    a.touches[0].id === b.touches[0].id &&
    a.touches[0].active === b.touches[0].active &&
    a.touches[0].x === b.touches[0].x &&
    a.touches[0].y === b.touches[0].y &&
    a.touches[1].id === b.touches[1].id &&
    a.touches[1].active === b.touches[1].active &&
    a.touches[1].x === b.touches[1].x &&
    a.touches[1].y === b.touches[1].y
  );
}

function isStateNonNeutral(s: ControllerState): boolean {
  return (
    s.buttons !== 0 ||
    Math.abs(s.lx) > 2500 ||
    Math.abs(s.ly) > 2500 ||
    Math.abs(s.rx) > 2500 ||
    Math.abs(s.ry) > 2500 ||
    s.l2 > 20 ||
    s.r2 > 20 ||
    s.touches[0].active ||
    s.touches[1].active
  );
}

function cloneState(src: ControllerState): ControllerState {
  return {
    ...src,
    touches: [{ ...src.touches[0] }, { ...src.touches[1] }],
  };
}

export class InputManager {
  private readonly webhid: WebHIDManager;
  private readonly gamepad: GamepadPoller;
  private readonly enableKeyboard: boolean;
  private readonly heartbeatMs: number;

  private gamepadState: ControllerState = createNeutralState();
  private webhidState: ControllerState | null = null;
  private virtualState: ControllerState = createNeutralState();
  // Phone motion sensors standing in for a controller IMU; null while off.
  private motionState: ControllerState | null = null;
  private motionSource: DeviceMotionSource | null = null;
  private pressedKeys = new Set<string>();
  // Keys map to controller buttons only while a stream wants them. Otherwise
  // Enter, Space and arrows must keep working for the page itself.
  private keyboardCaptureActive = false;

  private lastEmittedState: ControllerState = createNeutralState();
  private seq = 0;
  private running = false;
  private heartbeatTimer: ReturnType<typeof setInterval> | null = null;

  private gamepadsInfo: ConnectedGamepadInfo[] = [];
  private webhidInfo: WebHIDDeviceInfo[] = [];
  private onPhysicalActivity: (() => void) | null = null;
  private lastPhysicalActivityAt = 0;
  private vibrationSettings: VibrationSettings = loadVibrationSettings();
  private lastDeviceVibrateAt = 0;

  private readonly onKeyDown = (ev: KeyboardEvent) => {
    if (!this.enableKeyboard || !this.keyboardCaptureActive || isEditableTarget(ev.target)) return;
    if (ev.ctrlKey || ev.metaKey || ev.altKey) {
      // A browser or OS shortcut. macOS also withholds keyup for keys released
      // while Cmd is held, so drop everything rather than risk a stuck button.
      this.releaseKeys();
      return;
    }
    if (ev.code in KEYBOARD_BUTTON_MAP || ev.code === 'KeyW' || ev.code === 'KeyA' || ev.code === 'KeyS' || ev.code === 'KeyD') {
      ev.preventDefault();
      if (!this.pressedKeys.has(ev.code)) {
        this.pressedKeys.add(ev.code);
        this.emitIfChanged();
      }
    }
  };

  private readonly onKeyUp = (ev: KeyboardEvent) => {
    if (!this.enableKeyboard) return;
    if (this.pressedKeys.delete(ev.code)) {
      this.emitIfChanged();
    }
  };

  private readonly onFocusLost = () => {
    this.sendNeutralAndClear();
  };

  private readonly onVisibilityChange = () => {
    if (typeof document !== 'undefined' && document.hidden) {
      this.sendNeutralAndClear();
    }
  };

  constructor(private readonly options: InputManagerOptions) {
    this.enableKeyboard = options.enableKeyboard ?? true;
    this.heartbeatMs = options.heartbeatMs ?? DEFAULT_HEARTBEAT_MS;

    this.webhid = new WebHIDManager({
      onStateChange: (state) => {
        this.webhidState = state;
        this.emitIfChanged();
      },
      onDevicesChange: (devices) => {
        this.webhidInfo = devices;
        if (devices.length === 0) {
          this.webhidState = null;
        }
        this.notifyControllers();
        this.emitIfChanged();
      },
    });

    this.gamepad = new GamepadPoller({
      onState: (state) => {
        this.gamepadState = state;
        this.emitIfChanged();
      },
      onControllersChange: (controllers) => {
        this.gamepadsInfo = controllers;
        this.notifyControllers();
      },
      isIgnoredGamepad: (gp) => {
        const activeVidPids = this.webhid.getActiveVidPids();
        if (activeVidPids.size === 0) return false;
        const ids = parseGamepadIds(gp.id);
        if (!ids) return false;
        return activeVidPids.has(formatVidPid(ids.vendorId, ids.productId));
      },
    });
  }

  async start(): Promise<void> {
    if (this.running) return;
    this.running = true;

    await this.webhid.init().catch(() => []);
    if (!this.running) return;
    this.gamepad.start();

    if (typeof window !== 'undefined') {
      window.addEventListener('keydown', this.onKeyDown);
      window.addEventListener('keyup', this.onKeyUp);
      window.addEventListener('blur', this.onFocusLost);
    }
    if (typeof document !== 'undefined') {
      document.addEventListener('visibilitychange', this.onVisibilityChange);
    }

    this.heartbeatTimer = setInterval(() => {
      if (!this.running) return;
      this.emitCurrent(true);
    }, this.heartbeatMs);
  }

  async stop(): Promise<void> {
    if (!this.running) return;
    this.running = false;

    if (this.heartbeatTimer !== null) {
      clearInterval(this.heartbeatTimer);
      this.heartbeatTimer = null;
    }

    if (typeof window !== 'undefined') {
      window.removeEventListener('keydown', this.onKeyDown);
      window.removeEventListener('keyup', this.onKeyUp);
      window.removeEventListener('blur', this.onFocusLost);
    }
    if (typeof document !== 'undefined') {
      document.removeEventListener('visibilitychange', this.onVisibilityChange);
    }

    this.gamepad.stop();
    this.stopVibration();
    this.motionSource?.stop();
    this.motionSource = null;
    this.motionState = null;
    this.sendNeutralAndClear();
    await this.webhid.disconnectAll().catch(() => {});
  }

  getWebHIDManager(): WebHIDManager {
    return this.webhid;
  }

  getGamepadPoller(): GamepadPoller {
    return this.gamepad;
  }

  setProfile(id: string, profile: ControllerProfile): void {
    this.gamepad.setProfile(id, profile);
    if (profile.kind === 'nintendo') {
      this.webhid.setNintendoSwap(profile.nintendoSwap);
    }
  }

  /** Turns keyboard-to-controller mapping on while a stream is in front of the user. */
  setKeyboardCaptureActive(active: boolean): void {
    if (this.keyboardCaptureActive === active) return;
    this.keyboardCaptureActive = active;
    if (!active) {
      this.releaseKeys();
    }
  }

  private releaseKeys(): void {
    if (this.pressedKeys.size === 0) return;
    this.pressedKeys.clear();
    this.emitIfChanged();
  }

  setOnPhysicalActivity(cb: (() => void) | null): void {
    this.onPhysicalActivity = cb;
  }

  /**
   * Uses this device's motion sensors as the controller's gyro and
   * accelerometer. A controller that reports its own IMU (WebHID) still takes
   * precedence. Enabling must happen inside a user gesture on iOS, which only
   * shows its permission prompt then. Resolves to whether motion is now on.
   */
  async setDeviceMotionEnabled(enabled: boolean): Promise<boolean> {
    if (!enabled) {
      this.motionSource?.stop();
      this.motionSource = null;
      if (this.motionState) {
        this.motionState = null;
        this.emitIfChanged();
      }
      return false;
    }
    if (this.motionSource) return true;

    const source = new DeviceMotionSource((imu) => {
      if (this.motionSource !== source) return;
      const state = this.motionState ?? createNeutralState();
      state.hasImu = true;
      state.gyroX = imu.gyroX;
      state.gyroY = imu.gyroY;
      state.gyroZ = imu.gyroZ;
      state.accelX = imu.accelX;
      state.accelY = imu.accelY;
      state.accelZ = imu.accelZ;
      this.motionState = state;
      this.emitCurrent(false);
    });
    this.motionSource = source;
    const started = await source.start();
    if (!started && this.motionSource === source) {
      this.motionSource = null;
    }
    return started && this.motionSource === source;
  }

  getVibrationSettings(): VibrationSettings {
    return { ...this.vibrationSettings };
  }

  setVibrationSettings(next: VibrationSettings): void {
    this.vibrationSettings = {
      enabled: Boolean(next.enabled),
      intensity: Math.max(0, Math.min(1, Number.isFinite(next.intensity) ? next.intensity : 1)),
      deviceFallback: Boolean(next.deviceFallback),
    };
    if (typeof window !== 'undefined') {
      try {
        localStorage.setItem(VIBRATION_STORAGE_KEY, JSON.stringify(this.vibrationSettings));
      } catch {
        // Ignore storage restrictions
      }
    }
    if (!this.vibrationSettings.enabled || this.vibrationSettings.intensity === 0) {
      this.stopVibration();
    }
  }

  getVibrationCapabilities(): VibrationCapabilities {
    const navigatorVibrate =
      typeof navigator !== 'undefined' && typeof navigator.vibrate === 'function';
    return {
      webhidCount: this.webhid.getConnectedDevices().length,
      gamepadActuator: this.gamepad.hasHapticGamepad(),
      navigatorVibrate,
    };
  }

  async testVibration(): Promise<{ sent: boolean; targets: string[] }> {
    const caps = this.getVibrationCapabilities();
    const scale = this.vibrationSettings.enabled
      ? Math.max(0.25, this.vibrationSettings.intensity)
      : 1;
    const mag = Math.round(200 * scale);
    const targets: string[] = [];

    if (caps.webhidCount > 0) {
      await this.webhid.sendRumble(mag, mag);
      targets.push('WebHID Controller');
    }
    if (this.gamepad.setRumble(mag, mag)) {
      targets.push('Gamepad Actuator');
    }
    if (
      targets.length === 0 &&
      this.vibrationSettings.deviceFallback &&
      caps.navigatorVibrate
    ) {
      if (navigator.vibrate([120, 40, 120])) {
        targets.push('Device Vibrator');
      }
    }

    if (targets.length > 0) {
      setTimeout(() => {
        this.stopVibration();
      }, 240);
    }
    return { sent: targets.length > 0, targets };
  }

  private stopVibration(): void {
    void this.webhid.sendRumble(0, 0);
    this.gamepad.setRumble(0, 0);
    if (typeof navigator !== 'undefined' && typeof navigator.vibrate === 'function') {
      try {
        navigator.vibrate(0);
      } catch {
        // Ignore vibrate errors when backgrounded
      }
    }
  }

  setVirtualButtons(buttonsMask: number): void {
    this.virtualState.buttons = buttonsMask >>> 0;
    this.emitIfChanged();
  }

  setVirtualButton(buttonBit: number, pressed: boolean): void {
    if (pressed) {
      this.virtualState.buttons = (this.virtualState.buttons | buttonBit) >>> 0;
    } else {
      this.virtualState.buttons = (this.virtualState.buttons & ~buttonBit) >>> 0;
    }
    this.emitIfChanged();
  }

  setVirtualSticks(lx: number, ly: number, rx: number, ry: number): void {
    this.virtualState.lx = lx;
    this.virtualState.ly = ly;
    this.virtualState.rx = rx;
    this.virtualState.ry = ry;
    this.emitIfChanged();
  }

  setVirtualTriggers(l2: number, r2: number): void {
    this.virtualState.l2 = Math.max(0, Math.min(255, Math.round(l2)));
    this.virtualState.r2 = Math.max(0, Math.min(255, Math.round(r2)));
    this.emitIfChanged();
  }

  setTouchPoint(index: 0 | 1, point: TouchPoint): void {
    this.virtualState.touches[index] = {
      id: point.id,
      active: point.active,
      x: Math.max(0, Math.min(TOUCHPAD_WIDTH, Math.round(point.x))),
      y: Math.max(0, Math.min(TOUCHPAD_HEIGHT, Math.round(point.y))),
    };
    this.emitIfChanged();
  }

  setTouchPoints(touch0: TouchPoint, touch1: TouchPoint): void {
    this.setTouchPoint(0, touch0);
    this.setTouchPoint(1, touch1);
  }

  clearVirtualState(): void {
    this.virtualState = createNeutralState();
    this.emitIfChanged();
  }

  handleControlMessage(msg: ControlServerMessage): void {
    if (msg.type === 'rumble') {
      if (!this.vibrationSettings.enabled || this.vibrationSettings.intensity <= 0) {
        return;
      }
      const left = Math.max(0, Math.min(255, Math.round(msg.left * this.vibrationSettings.intensity)));
      const right = Math.max(0, Math.min(255, Math.round(msg.right * this.vibrationSettings.intensity)));

      const hasWebHID = this.webhid.getConnectedDevices().length > 0;
      if (hasWebHID) {
        void this.webhid.sendRumble(left, right);
      }
      const padTriggered = this.gamepad.setRumble(left, right);

      if (
        !hasWebHID &&
        !padTriggered &&
        this.vibrationSettings.deviceFallback &&
        typeof navigator !== 'undefined' &&
        typeof navigator.vibrate === 'function'
      ) {
        const peak = Math.max(left, right);
        if (peak === 0) {
          navigator.vibrate(0);
        } else {
          const now = performance.now();
          if (now - this.lastDeviceVibrateAt >= 100) {
            this.lastDeviceVibrateAt = now;
            const ms = Math.max(20, Math.min(180, Math.round((peak / 255) * 140)));
            navigator.vibrate(ms);
          }
        }
      }
    } else if (msg.type === 'led') {
      void this.webhid.sendLed(msg.r, msg.g, msg.b);
    } else if (msg.type === 'adaptiveTrigger') {
      void this.webhid.sendAdaptiveTrigger(msg.side, msg.mode, msg.params);
    }
  }

  getLatestState(): ControllerState {
    return this.composeState();
  }

  getConnectedControllers(): {
    gamepads: ConnectedGamepadInfo[];
    webhid: WebHIDDeviceInfo[];
  } {
    return {
      gamepads: this.gamepad.getConnectedControllers(),
      webhid: this.webhid.getConnectedDevices(),
    };
  }

  private notifyControllers(): void {
    this.options.onControllersChange?.({
      gamepads: this.gamepadsInfo,
      webhid: this.webhidInfo,
    });
  }

  private composeKeyboardState(): ControllerState {
    const k = createNeutralState();
    if (!this.enableKeyboard || this.pressedKeys.size === 0) {
      return k;
    }

    let buttons = 0;
    for (const code of this.pressedKeys) {
      const bit = KEYBOARD_BUTTON_MAP[code];
      if (bit) buttons |= bit;
    }

    if (buttons & PSButton.L2) k.l2 = 255;
    if (buttons & PSButton.R2) k.r2 = 255;

    const up = this.pressedKeys.has('KeyW');
    const down = this.pressedKeys.has('KeyS');
    const left = this.pressedKeys.has('KeyA');
    const right = this.pressedKeys.has('KeyD');

    let dx = (right ? 1 : 0) - (left ? 1 : 0);
    let dy = (down ? 1 : 0) - (up ? 1 : 0);
    if (dx !== 0 && dy !== 0) {
      const invSqrt2 = Math.SQRT1_2;
      dx *= invSqrt2;
      dy *= invSqrt2;
    }

    k.lx = dx < 0 ? Math.round(dx * 32768) : Math.round(dx * 32767);
    k.ly = dy < 0 ? Math.round(dy * 32768) : Math.round(dy * 32767);
    k.buttons = buttons >>> 0;
    return k;
  }

  private composeState(): ControllerState {
    const out = createNeutralState();
    const kb = this.composeKeyboardState();
    const sources: ControllerState[] = [this.gamepadState, this.virtualState, kb];
    if (this.webhidState) {
      sources.unshift(this.webhidState);
    }
    if (this.motionState) {
      // Last, so a controller's own IMU wins over the phone's sensors.
      sources.push(this.motionState);
    }

    for (const src of sources) {
      out.buttons = (out.buttons | src.buttons) >>> 0;
      if (Math.abs(src.lx) > Math.abs(out.lx)) out.lx = src.lx;
      if (Math.abs(src.ly) > Math.abs(out.ly)) out.ly = src.ly;
      if (Math.abs(src.rx) > Math.abs(out.rx)) out.rx = src.rx;
      if (Math.abs(src.ry) > Math.abs(out.ry)) out.ry = src.ry;
      if (src.l2 > out.l2) out.l2 = src.l2;
      if (src.r2 > out.r2) out.r2 = src.r2;

      if (src.touches[0].active && !out.touches[0].active) {
        out.touches[0] = { ...src.touches[0] };
      }
      if (src.touches[1].active && !out.touches[1].active) {
        out.touches[1] = { ...src.touches[1] };
      }

      if (src.hasImu && !out.hasImu) {
        out.hasImu = true;
        out.gyroX = src.gyroX;
        out.gyroY = src.gyroY;
        out.gyroZ = src.gyroZ;
        out.accelX = src.accelX;
        out.accelY = src.accelY;
        out.accelZ = src.accelZ;
      }
    }

    return out;
  }

  private emitIfChanged(): void {
    if (!this.running) return;
    if (this.onPhysicalActivity && this.hasActivePhysicalInput()) {
      const now = performance.now();
      if (now - this.lastPhysicalActivityAt >= 150) {
        this.lastPhysicalActivityAt = now;
        this.onPhysicalActivity();
      }
    }
    this.emitCurrent(false);
  }

  private hasActivePhysicalInput(): boolean {
    if (this.pressedKeys.size > 0) return true;
    if (isStateNonNeutral(this.gamepadState)) return true;
    if (this.webhidState && isStateNonNeutral(this.webhidState)) return true;
    return false;
  }

  private emitCurrent(force: boolean): void {
    const hidden = typeof document !== 'undefined' && document.hidden;
    const state = hidden ? createNeutralState() : this.composeState();

    if (!force && statesEqual(state, this.lastEmittedState)) {
      return;
    }

    const seq = this.seq & 0xffff;
    this.seq = (this.seq + 1) & 0xffff;
    state.seq = seq;

    this.lastEmittedState = cloneState(state);
    const frame = encodeInputFrame(state, seq);
    this.options.onFrame(frame, state);
  }

  private sendNeutralAndClear(): void {
    this.pressedKeys.clear();
    this.virtualState = createNeutralState();
    this.gamepadState = createNeutralState();
    this.webhidState = null;

    const neutral = createNeutralState();
    const seq = this.seq & 0xffff;
    this.seq = (this.seq + 1) & 0xffff;
    neutral.seq = seq;

    this.lastEmittedState = cloneState(neutral);
    this.options.onFrame(encodeInputFrame(neutral, seq), neutral);
  }
}
