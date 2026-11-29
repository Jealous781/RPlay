import {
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
import {
  KbmMapper,
  loadKbmConfig,
  mouseButtonCode,
  pointerLockSupported,
  saveKbmConfig,
  sanitizeKbmConfig,
  wheelDeltaPx,
  type KbmConfig,
  type KbmPresence,
} from './kbm';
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
    kbm: KbmPresence;
  }) => void;
  enableKeyboard?: boolean;
  heartbeatMs?: number;
}

const DEFAULT_HEARTBEAT_MS = 50;
// Mouse motion is sampled on this cadence (≈125 Hz) rather than per event, so
// a 1000 Hz mouse doesn't flood the input channel.
const KBM_TICK_MS = 8;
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

function isEditableTarget(target: EventTarget | null): boolean {
  if (!target || typeof HTMLElement === 'undefined' || !(target instanceof HTMLElement)) {
    return false;
  }
  const tag = target.tagName;
  return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || target.isContentEditable;
}

function initialKbmPresence(): KbmPresence {
  let finePointer = false;
  try {
    finePointer =
      typeof window !== 'undefined' &&
      typeof window.matchMedia === 'function' &&
      window.matchMedia('(any-pointer: fine)').matches;
  } catch {
    finePointer = false;
  }
  const touch = typeof navigator !== 'undefined' && navigator.maxTouchPoints > 0;
  return {
    // A desktop without a touchscreen almost certainly has both. Elsewhere,
    // wait for the first key press or mouse pointer event.
    keyboard: finePointer && !touch,
    mouse: finePointer && !touch,
    pointerLock: pointerLockSupported(),
  };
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
  // Keyboard & mouse bindings. Keys map to controller input only while a
  // stream wants them (or the settings test area holds the pointer); otherwise
  // Enter, Space and arrows must keep working for the page itself.
  private kbmConfig: KbmConfig = loadKbmConfig();
  private readonly kbm = new KbmMapper(this.kbmConfig);
  private keyboardCaptureActive = false;
  private kbmTestCapture = false;
  private kbmTimer: ReturnType<typeof setTimeout> | null = null;
  private kbmPresence: KbmPresence = initialKbmPresence();
  private finePointerQuery: MediaQueryList | null = null;
  // Set once pointerrawupdate delivers real movement; pointermove is then
  // ignored so motion isn't counted twice.
  private rawMotionSeen = false;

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
    if (!isEditableTarget(ev.target)) {
      this.notePresence({ keyboard: true });
    }
    if (!this.keyCaptureOn() || isEditableTarget(ev.target)) return;
    if (ev.metaKey || this.isUnboundModifierChord(ev)) {
      // A browser or OS shortcut. macOS also withholds keyup for keys released
      // while Cmd is held, so drop everything rather than risk a stuck button.
      this.releaseKeys();
      return;
    }
    if (!this.kbm.isBound(ev.code)) return;
    ev.preventDefault();
    if (this.kbm.press(ev.code)) {
      this.emitIfChanged();
    }
  };

  private readonly onKeyUp = (ev: KeyboardEvent) => {
    if (!this.enableKeyboard) return;
    if (this.kbm.release(ev.code)) {
      ev.preventDefault();
      this.emitIfChanged();
    }
  };

  // Ctrl/Alt combos are shortcuts unless the user bound that modifier (crouch
  // on Ctrl, walk on Alt) and is holding it as a game input.
  private isUnboundModifierChord(ev: KeyboardEvent): boolean {
    if (ev.ctrlKey && !/^Control/.test(ev.code) &&
        !this.kbm.isPressed('ControlLeft') && !this.kbm.isPressed('ControlRight')) {
      return true;
    }
    if (ev.altKey && !/^Alt/.test(ev.code) &&
        !this.kbm.isPressed('AltLeft') && !this.kbm.isPressed('AltRight')) {
      return true;
    }
    return false;
  }

  private readonly onPresencePointer = (ev: PointerEvent) => {
    if (ev.pointerType === 'mouse') this.notePresence({ mouse: true });
  };

  private readonly onFinePointerChange = (ev: MediaQueryListEvent) => {
    if (ev.matches) this.notePresence({ mouse: true });
  };

  private readonly onMouseDown = (ev: MouseEvent) => {
    if (!this.mouseCaptureOn()) return;
    const code = mouseButtonCode(ev.button);
    if (!this.kbm.isBound(code)) return;
    ev.preventDefault();
    if (this.kbm.press(code)) this.emitIfChanged();
  };

  private readonly onMouseUp = (ev: MouseEvent) => {
    if (this.kbm.release(mouseButtonCode(ev.button))) {
      ev.preventDefault();
      this.emitIfChanged();
    }
  };

  private readonly onContextMenu = (ev: Event) => {
    if (this.mouseCaptureOn()) ev.preventDefault();
  };

  private readonly onWheel = (ev: WheelEvent) => {
    if (!this.mouseCaptureOn()) return;
    ev.preventDefault();
    if (this.kbm.wheel(wheelDeltaPx(ev), performance.now())) {
      this.emitIfChanged();
      this.scheduleKbmTick();
    }
  };

  private readonly onRawMotion = (ev: PointerEvent) => {
    if (ev.movementX !== 0 || ev.movementY !== 0) this.rawMotionSeen = true;
    this.handleMotion(ev);
  };

  private readonly onMotion = (ev: MouseEvent) => {
    if (this.rawMotionSeen) return;
    this.handleMotion(ev);
  };

  private handleMotion(ev: MouseEvent): void {
    if (!this.mouseCaptureOn()) return;
    this.kbm.addMouseMotion(ev.movementX, ev.movementY, performance.now());
    this.scheduleKbmTick();
  }

  private readonly onPointerLockChange = () => {
    if (typeof document !== 'undefined' && document.pointerLockElement) return;
    this.kbmTestCapture = false;
    this.releaseKbmMouse();
  };

  private readonly kbmTick = () => {
    this.kbmTimer = null;
    if (!this.running) return;
    this.emitIfChanged();
    if (this.kbm.needsTicking(performance.now())) this.scheduleKbmTick();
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
      window.addEventListener('pointermove', this.onPresencePointer, { passive: true });
      window.addEventListener('pointerdown', this.onPresencePointer, { passive: true });
      try {
        this.finePointerQuery = window.matchMedia?.('(any-pointer: fine)') ?? null;
        this.finePointerQuery?.addEventListener?.('change', this.onFinePointerChange);
      } catch {
        this.finePointerQuery = null;
      }
    }
    if (typeof document !== 'undefined') {
      document.addEventListener('visibilitychange', this.onVisibilityChange);
      document.addEventListener('pointerlockchange', this.onPointerLockChange);
      document.addEventListener('mousedown', this.onMouseDown);
      document.addEventListener('mouseup', this.onMouseUp);
      document.addEventListener('contextmenu', this.onContextMenu);
      document.addEventListener('wheel', this.onWheel, { passive: false });
      document.addEventListener('mousemove', this.onMotion);
      if ('onpointerrawupdate' in document) {
        document.addEventListener('pointerrawupdate' as 'pointermove', this.onRawMotion);
      }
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

    if (this.kbmTimer !== null) {
      clearTimeout(this.kbmTimer);
      this.kbmTimer = null;
    }

    if (typeof window !== 'undefined') {
      window.removeEventListener('keydown', this.onKeyDown);
      window.removeEventListener('keyup', this.onKeyUp);
      window.removeEventListener('blur', this.onFocusLost);
      window.removeEventListener('pointermove', this.onPresencePointer);
      window.removeEventListener('pointerdown', this.onPresencePointer);
      this.finePointerQuery?.removeEventListener?.('change', this.onFinePointerChange);
      this.finePointerQuery = null;
    }
    if (typeof document !== 'undefined') {
      document.removeEventListener('visibilitychange', this.onVisibilityChange);
      document.removeEventListener('pointerlockchange', this.onPointerLockChange);
      document.removeEventListener('mousedown', this.onMouseDown);
      document.removeEventListener('mouseup', this.onMouseUp);
      document.removeEventListener('contextmenu', this.onContextMenu);
      document.removeEventListener('wheel', this.onWheel);
      document.removeEventListener('mousemove', this.onMotion);
      document.removeEventListener('pointerrawupdate' as 'pointermove', this.onRawMotion);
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

  /** Turns keyboard & mouse mapping on while a stream is in front of the user. */
  setKeyboardCaptureActive(active: boolean): void {
    if (this.keyboardCaptureActive === active) return;
    this.keyboardCaptureActive = active;
    if (!active && !this.kbmTestCapture) {
      this.releaseKeys();
    }
  }

  /**
   * Lets the settings dialog's test area drive the mapping while it holds the
   * pointer lock, so sensitivity can be tuned against the live monitor.
   * Cleared automatically when the pointer lock ends.
   */
  setKbmTestCapture(active: boolean): void {
    if (this.kbmTestCapture === active) return;
    this.kbmTestCapture = active;
    if (!active && !this.keyboardCaptureActive) {
      this.releaseKeys();
    }
  }

  getKbmConfig(): KbmConfig {
    return sanitizeKbmConfig(this.kbmConfig);
  }

  /** Applies and persists keyboard & mouse settings. */
  setKbmConfig(next: KbmConfig): void {
    this.kbmConfig = sanitizeKbmConfig(next);
    this.kbm.setConfig(this.kbmConfig);
    saveKbmConfig(this.kbmConfig);
    this.emitIfChanged();
  }

  getKbmPresence(): KbmPresence {
    return { ...this.kbmPresence };
  }

  private notePresence(seen: Partial<Pick<KbmPresence, 'keyboard' | 'mouse'>>): void {
    const next = {
      ...this.kbmPresence,
      keyboard: this.kbmPresence.keyboard || seen.keyboard === true,
      mouse: this.kbmPresence.mouse || seen.mouse === true,
    };
    if (next.keyboard === this.kbmPresence.keyboard && next.mouse === this.kbmPresence.mouse) return;
    this.kbmPresence = next;
    this.notifyControllers();
  }

  private keyCaptureOn(): boolean {
    return (
      this.enableKeyboard &&
      this.kbmConfig.enabled &&
      (this.keyboardCaptureActive || this.kbmTestCapture)
    );
  }

  private mouseCaptureOn(): boolean {
    return (
      this.running &&
      this.keyCaptureOn() &&
      typeof document !== 'undefined' &&
      document.pointerLockElement != null
    );
  }

  private scheduleKbmTick(): void {
    if (this.kbmTimer === null && this.running) {
      this.kbmTimer = setTimeout(this.kbmTick, KBM_TICK_MS);
    }
  }

  private releaseKbmMouse(): void {
    this.kbm.releaseMouse();
    this.emitIfChanged();
  }

  private releaseKeys(): void {
    if (!this.kbm.hasPressed() && !this.kbm.needsTicking(performance.now())) return;
    this.kbm.releaseAll();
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
    kbm: KbmPresence;
  } {
    return {
      gamepads: this.gamepad.getConnectedControllers(),
      webhid: this.webhid.getConnectedDevices(),
      kbm: this.getKbmPresence(),
    };
  }

  private notifyControllers(): void {
    this.options.onControllersChange?.({
      gamepads: this.gamepadsInfo,
      webhid: this.webhidInfo,
      kbm: this.getKbmPresence(),
    });
  }

  private composeKeyboardState(): ControllerState {
    if (!this.enableKeyboard) return createNeutralState();
    return this.kbm.compose(performance.now());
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
    if (this.kbm.hasPressed() || this.kbm.needsTicking(performance.now())) return true;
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
    this.kbm.releaseAll();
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
