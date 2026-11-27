import { createNeutralState, type ControllerState } from '../canonical';
import {
  DS4_PIDS,
  DS4_VENDOR_ID,
  parseDS4Report,
  sendDS4Output,
} from './ds4';
import {
  DUALSENSE_PIDS,
  DUALSENSE_VENDOR_ID,
  parseDualSenseReport,
  sendDualSenseOutput,
  type HIDDeviceLike,
} from './dualsense';
import {
  enableSwitchProFullMode,
  parseSwitchProReport,
  sendSwitchProRumble,
  SWITCH_PRO_PRODUCT_ID,
  SWITCH_PRO_VENDOR_ID,
} from './switch_pro';

export interface HIDDeviceFilter {
  vendorId?: number;
  productId?: number;
  usagePage?: number;
  usage?: number;
}

export interface HIDCollectionInfo {
  usagePage?: number;
  usage?: number;
}

export interface HIDInputReportEvent {
  readonly device: HIDDevice;
  readonly reportId: number;
  readonly data: DataView;
}

export interface HIDConnectionEvent {
  readonly device: HIDDevice;
}

export interface HIDDevice extends HIDDeviceLike {
  readonly collections?: HIDCollectionInfo[];
  open(): Promise<void>;
  close(): Promise<void>;
  addEventListener(type: 'inputreport', listener: (ev: HIDInputReportEvent) => void): void;
  removeEventListener(type: 'inputreport', listener: (ev: HIDInputReportEvent) => void): void;
}

export interface HIDInterface {
  getDevices(): Promise<HIDDevice[]>;
  requestDevice(options: { filters: HIDDeviceFilter[] }): Promise<HIDDevice[]>;
  addEventListener(type: 'connect' | 'disconnect', listener: (ev: HIDConnectionEvent) => void): void;
  removeEventListener(type: 'connect' | 'disconnect', listener: (ev: HIDConnectionEvent) => void): void;
}

interface NavigatorWithHID {
  hid?: HIDInterface;
}

export type WebHIDKind = 'dualsense' | 'ds4' | 'switch_pro';

export interface WebHIDDeviceInfo {
  key: string;
  kind: WebHIDKind;
  vendorId: number;
  productId: number;
  productName: string;
  bluetooth: boolean;
}

export interface WebHIDManagerOptions {
  onStateChange?: (state: ControllerState) => void;
  onDevicesChange?: (devices: WebHIDDeviceInfo[]) => void;
  nintendoSwap?: boolean;
}

interface ManagedDevice {
  info: WebHIDDeviceInfo;
  device: HIDDevice;
  state: ControllerState | null;
  rumblePacket: number;
  listener: (ev: HIDInputReportEvent) => void;
}

const SUPPORTED_FILTERS: HIDDeviceFilter[] = [
  { vendorId: DUALSENSE_VENDOR_ID, productId: DUALSENSE_PIDS[0] },
  { vendorId: DUALSENSE_VENDOR_ID, productId: DUALSENSE_PIDS[1] },
  { vendorId: DS4_VENDOR_ID, productId: DS4_PIDS[0] },
  { vendorId: DS4_VENDOR_ID, productId: DS4_PIDS[1] },
  { vendorId: SWITCH_PRO_VENDOR_ID, productId: SWITCH_PRO_PRODUCT_ID },
];

function classifyDevice(vendorId: number, productId: number): WebHIDKind | null {
  if (vendorId === DUALSENSE_VENDOR_ID && (DUALSENSE_PIDS as readonly number[]).includes(productId)) {
    return 'dualsense';
  }
  if (vendorId === DS4_VENDOR_ID && (DS4_PIDS as readonly number[]).includes(productId)) {
    return 'ds4';
  }
  if (vendorId === SWITCH_PRO_VENDOR_ID && productId === SWITCH_PRO_PRODUCT_ID) {
    return 'switch_pro';
  }
  return null;
}

export function formatVidPid(vendorId: number, productId: number): string {
  return `${vendorId.toString(16).padStart(4, '0')}:${productId.toString(16).padStart(4, '0')}`;
}

function getHID(): HIDInterface | null {
  if (typeof navigator === 'undefined' || !('hid' in navigator)) {
    return null;
  }
  const nav = navigator as unknown as NavigatorWithHID;
  if (!nav.hid || typeof nav.hid.getDevices !== 'function') {
    return null;
  }
  return nav.hid;
}

export class WebHIDManager {
  private readonly devices = new Map<HIDDevice, ManagedDevice>();
  private initialized = false;
  private deviceCounter = 0;
  private nintendoSwap: boolean;

  private readonly onConnect = (ev: HIDConnectionEvent) => {
    void this.attachDevice(ev.device);
  };

  private readonly onDisconnect = (ev: HIDConnectionEvent) => {
    this.detachDevice(ev.device);
  };

  constructor(private readonly options: WebHIDManagerOptions = {}) {
    this.nintendoSwap = options.nintendoSwap ?? true;
  }

  static isSupported(): boolean {
    return getHID() !== null;
  }

  setNintendoSwap(enabled: boolean): void {
    this.nintendoSwap = enabled;
  }

  async init(): Promise<WebHIDDeviceInfo[]> {
    const hid = getHID();
    if (!hid) {
      return [];
    }

    if (!this.initialized) {
      this.initialized = true;
      hid.addEventListener('connect', this.onConnect);
      hid.addEventListener('disconnect', this.onDisconnect);
    }

    const permitted = await hid.getDevices();
    for (const dev of permitted) {
      await this.attachDevice(dev);
    }

    return this.getConnectedDevices();
  }

  async requestAndConnect(): Promise<WebHIDDeviceInfo[]> {
    const hid = getHID();
    if (!hid) {
      throw new Error('WebHID is not supported in this browser');
    }

    if (!this.initialized) {
      await this.init();
    }

    const chosen = await hid.requestDevice({ filters: SUPPORTED_FILTERS });
    for (const dev of chosen) {
      await this.attachDevice(dev);
    }

    return this.getConnectedDevices();
  }

  async disconnectAll(): Promise<void> {
    const hid = getHID();
    if (hid && this.initialized) {
      hid.removeEventListener('connect', this.onConnect);
      hid.removeEventListener('disconnect', this.onDisconnect);
      this.initialized = false;
    }

    const entries = Array.from(this.devices.values());
    this.devices.clear();

    for (const entry of entries) {
      entry.device.removeEventListener('inputreport', entry.listener);
      if (entry.device.opened) {
        await entry.device.close().catch(() => {});
      }
    }

    this.options.onDevicesChange?.([]);
  }

  getConnectedDevices(): WebHIDDeviceInfo[] {
    return Array.from(this.devices.values(), (d) => d.info);
  }

  getActiveVidPids(): Set<string> {
    const set = new Set<string>();
    for (const entry of this.devices.values()) {
      set.add(formatVidPid(entry.info.vendorId, entry.info.productId));
    }
    return set;
  }

  getState(): ControllerState | null {
    let merged: ControllerState | null = null;

    for (const entry of this.devices.values()) {
      if (!entry.state) continue;
      if (!merged) {
        merged = {
          ...entry.state,
          touches: [{ ...entry.state.touches[0] }, { ...entry.state.touches[1] }],
        };
        continue;
      }

      merged.buttons = (merged.buttons | entry.state.buttons) >>> 0;
      if (Math.abs(entry.state.lx) > Math.abs(merged.lx)) merged.lx = entry.state.lx;
      if (Math.abs(entry.state.ly) > Math.abs(merged.ly)) merged.ly = entry.state.ly;
      if (Math.abs(entry.state.rx) > Math.abs(merged.rx)) merged.rx = entry.state.rx;
      if (Math.abs(entry.state.ry) > Math.abs(merged.ry)) merged.ry = entry.state.ry;
      if (entry.state.l2 > merged.l2) merged.l2 = entry.state.l2;
      if (entry.state.r2 > merged.r2) merged.r2 = entry.state.r2;

      if (entry.state.touches[0].active && !merged.touches[0].active) {
        merged.touches[0] = { ...entry.state.touches[0] };
      }
      if (entry.state.touches[1].active && !merged.touches[1].active) {
        merged.touches[1] = { ...entry.state.touches[1] };
      }
      if (entry.state.hasImu && !merged.hasImu) {
        merged.hasImu = true;
        merged.gyroX = entry.state.gyroX;
        merged.gyroY = entry.state.gyroY;
        merged.gyroZ = entry.state.gyroZ;
        merged.accelX = entry.state.accelX;
        merged.accelY = entry.state.accelY;
        merged.accelZ = entry.state.accelZ;
      }
    }

    return merged;
  }

  async sendRumble(left: number, right: number): Promise<void> {
    const tasks: Promise<void>[] = [];
    for (const entry of this.devices.values()) {
      if (entry.info.kind === 'dualsense') {
        tasks.push(
          sendDualSenseOutput(entry.device, entry.info.bluetooth, {
            leftRumble: left,
            rightRumble: right,
          }).catch(() => {}),
        );
      } else if (entry.info.kind === 'ds4') {
        tasks.push(
          sendDS4Output(entry.device, entry.info.bluetooth, {
            leftRumble: left,
            rightRumble: right,
          }).catch(() => {}),
        );
      } else if (entry.info.kind === 'switch_pro') {
        entry.rumblePacket = (entry.rumblePacket + 1) & 0x0f;
        tasks.push(
          sendSwitchProRumble(entry.device, left, right, entry.rumblePacket).catch(() => {}),
        );
      }
    }
    await Promise.all(tasks);
  }

  async sendLed(r: number, g: number, b: number): Promise<void> {
    const tasks: Promise<void>[] = [];
    for (const entry of this.devices.values()) {
      if (entry.info.kind === 'dualsense') {
        tasks.push(
          sendDualSenseOutput(entry.device, entry.info.bluetooth, {
            led: { r, g, b },
          }).catch(() => {}),
        );
      } else if (entry.info.kind === 'ds4') {
        tasks.push(
          sendDS4Output(entry.device, entry.info.bluetooth, {
            led: { r, g, b },
          }).catch(() => {}),
        );
      }
    }
    await Promise.all(tasks);
  }

  async sendAdaptiveTrigger(
    side: 'left' | 'right',
    mode: number,
    params: number[],
  ): Promise<void> {
    const tasks: Promise<void>[] = [];
    for (const entry of this.devices.values()) {
      if (entry.info.kind !== 'dualsense') continue;
      tasks.push(
        sendDualSenseOutput(
          entry.device,
          entry.info.bluetooth,
          side === 'left'
            ? { leftTrigger: { mode, params } }
            : { rightTrigger: { mode, params } },
        ).catch(() => {}),
      );
    }
    await Promise.all(tasks);
  }

  private async attachDevice(device: HIDDevice): Promise<void> {
    if (this.devices.has(device)) {
      return;
    }

    const kind = classifyDevice(device.vendorId, device.productId);
    if (!kind) {
      return;
    }

    if (!device.opened) {
      try {
        await device.open();
      } catch {
        return;
      }
    }

    this.deviceCounter += 1;
    const info: WebHIDDeviceInfo = {
      key: `${formatVidPid(device.vendorId, device.productId)}#${this.deviceCounter}`,
      kind,
      vendorId: device.vendorId,
      productId: device.productId,
      productName: device.productName || kind.toUpperCase(),
      bluetooth: false,
    };

    const managed: ManagedDevice = {
      info,
      device,
      state: createNeutralState(),
      rumblePacket: 0,
      listener: (ev: HIDInputReportEvent) => {
        this.handleInputReport(managed, ev);
      },
    };

    this.devices.set(device, managed);
    device.addEventListener('inputreport', managed.listener);

    if (kind === 'switch_pro') {
      await enableSwitchProFullMode(device).catch(() => {});
    }

    this.options.onDevicesChange?.(this.getConnectedDevices());
  }

  private detachDevice(device: HIDDevice): void {
    const entry = this.devices.get(device);
    if (!entry) return;

    device.removeEventListener('inputreport', entry.listener);
    this.devices.delete(device);

    const next = this.getState() ?? createNeutralState();
    this.options.onStateChange?.(next);
    this.options.onDevicesChange?.(this.getConnectedDevices());
  }

  private handleInputReport(managed: ManagedDevice, ev: HIDInputReportEvent): void {
    let parsed: ControllerState | null = null;

    if (managed.info.kind === 'dualsense') {
      if (ev.reportId === 0x31) managed.info.bluetooth = true;
      parsed = parseDualSenseReport(ev.reportId, ev.data);
    } else if (managed.info.kind === 'ds4') {
      if (ev.reportId === 0x11) managed.info.bluetooth = true;
      parsed = parseDS4Report(ev.reportId, ev.data);
    } else if (managed.info.kind === 'switch_pro') {
      parsed = parseSwitchProReport(ev.reportId, ev.data, this.nintendoSwap);
    }

    if (!parsed) return;

    managed.state = parsed;
    const merged = this.getState();
    if (merged) {
      this.options.onStateChange?.(merged);
    }
  }
}
