export type DeviceLabel = { name?: string; avd_name?: string; device_name?: string; model?: string; serial: string }
export function deviceDisplayName(device: DeviceLabel): string {
  return device.name || device.avd_name || device.device_name || device.model || device.serial
}
