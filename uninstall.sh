#!/usr/bin/env bash
set -euo pipefail

INSTALL_DIR="${INSTALL_DIR:-$HOME/.local/bin}"
BINARY_PATH="$INSTALL_DIR/wiki"
AUTO_YES=false

# Hỗ trợ cờ -y hoặc --yes để bỏ qua bước hỏi xác nhận (tiện cho CI/script tự động)
for arg in "$@"; do
  case "$arg" in
    -y|--yes)
      AUTO_YES=true
      ;;
  esac
done

# 1. Lấy đường dẫn file/thư mục config TRƯỚC KHI xóa binary
SETTINGS_PATH=""
if [ -x "$BINARY_PATH" ]; then
  SETTINGS_PATH="$("$BINARY_PATH" config path 2>/dev/null || true)"
elif command -v wiki >/dev/null 2>&1; then
  # Fallback nếu binary được cài ở một thư mục khác nằm trong PATH
  BINARY_PATH="$(command -v wiki)"
  SETTINGS_PATH="$("$BINARY_PATH" config path 2>/dev/null || true)"
fi

# Fallback mặc định nếu không thể gọi binary để lấy đường dẫn
if [ -z "$SETTINGS_PATH" ]; then
  SETTINGS_PATH="${XDG_CONFIG_HOME:-$HOME/.config}/wiki/settings.json"
fi
CONFIG_DIR="$(dirname "$SETTINGS_PATH")"

# 2. Xóa file binary
if [ -f "$BINARY_PATH" ] || [ -L "$BINARY_PATH" ]; then
  echo "-> Removing binary: $BINARY_PATH"
  rm -f "$BINARY_PATH"
else
  echo "-> Binary not found at $BINARY_PATH (already removed?)"
fi

# 3. Hỏi xóa thư mục cấu hình (~/.config/wiki)
# Lưu ý: Tuyệt đối KHÔNG xóa thư mục vault/ chứa dữ liệu ghi chú của người dùng
if [ -d "$CONFIG_DIR" ]; then
  if [ "$AUTO_YES" = true ]; then
    echo "-> Removing config directory: $CONFIG_DIR"
    rm -rf "$CONFIG_DIR"
  else
    echo ""
    read -r -p "Do you want to remove the configuration directory ($CONFIG_DIR)? [y/N] " response
    case "$response" in
      [yY][eE][sS]|[yY])
        echo "-> Removing config directory: $CONFIG_DIR"
        rm -rf "$CONFIG_DIR"
        ;;
      *)
        echo "-> Kept configuration directory: $CONFIG_DIR"
        ;;
    esac
  fi
fi

echo "-> Uninstalled wiki successfully."
