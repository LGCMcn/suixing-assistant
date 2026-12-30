import 'dart:convert';

// Mirror the write contract in profiles.go. The server still owns uniqueness,
// authorization and endpoint eligibility.
const modelProtocols = ['chat', 'responses', 'messages'];
final _modelId = RegExp(r'^[a-zA-Z0-9][a-zA-Z0-9_./:@+-]{0,159}$');
final _region = RegExp(r'^[a-z][a-z0-9-]{1,62}$');
final _control = RegExp(r'[\x00-\x1f\x7f-\x9f]');

bool validModel(String id) => _modelId.hasMatch(id);

List<String> modelIds(String input) => input
    .split(RegExp(r'[\r\n,，]'))
    .map((s) => s.trim())
    .where((s) => s.isNotEmpty)
    .toSet()
    .toList();

String baseUrl(String input) => input.trim().replaceFirst(RegExp(r'/+$'), '');

String? _endpointError(String value) {
  const invalid = '请填写 HTTPS 基础地址，不含凭据、空格、查询参数或片段。';
  final uri = Uri.tryParse(value);
  if (utf8.encode(value).length > 512 ||
      uri == null ||
      !uri.isScheme('https') ||
      uri.host.isEmpty ||
      uri.userInfo.isNotEmpty ||
      RegExp(r'[\s\\?#]').hasMatch(value) ||
      _control.hasMatch(value)) {
    return invalid;
  }
  // Uri normalizes dot segments. Check the original path before normalization.
  final start = value.indexOf('://') + 3;
  final slash = value.indexOf('/', start);
  if (value.substring(start, slash < 0 ? null : slash).contains('@')) {
    return invalid;
  }
  if (slash >= 0) {
    try {
      final rawPath = value.substring(slash).replaceAllMapped(
        RegExp(r'[^\x00-\x7f]+'),
        (match) => Uri.encodeComponent(match[0]!),
      );
      final path = Uri.decodeComponent(rawPath);
      if (path.contains('..')) return invalid;
      for (final suffix in ['/chat/completions', '/messages', '/responses', '/models']) {
        if (path.endsWith(suffix)) return '请从 Base URL 末尾移除 $suffix。';
      }
    } on FormatException {
      return invalid;
    } on ArgumentError {
      return invalid;
    }
  }
  return null;
}

bool _credential(String value) =>
    value.isNotEmpty &&
    utf8.encode(value).length <= 4096 &&
    !_control.hasMatch(value) &&
    !RegExp(r'\s').hasMatch(value);

String? connectionError({
  required String label,
  required String endpoint,
  required String protocol,
  required String region,
  required List<String> models,
  required String access,
  required String secret,
  required bool cloud,
  required bool requireKeys,
}) {
  if (label.isEmpty || label.runes.length > 64 || _control.hasMatch(label)) {
    return '连接名称需 1–64 个字符，不能含控制字符。';
  }
  final error = _endpointError(endpoint);
  if (error != null) return error;
  if (cloud) {
    if (!_region.hasMatch(region)) return '地域 ID 需 2–63 位，以小写字母开头，仅用小写字母、数字和短横线。';
    if (access.isEmpty != secret.isEmpty) return '请同时填写两项云凭据。';
  } else {
    if (!modelProtocols.contains(protocol)) return '请选择接口协议。';
    if (models.length > 96) return '每条连接最多保存 96 个模型。';
    if (!models.every(validModel)) return '模型 ID 须以字母或数字开头，最多 160 位，可含 _ . / : @ + -。';
  }
  if (requireKeys && secret.isEmpty) {
    return cloud ? '请填写两项云凭据。' : '请填写 API Key。';
  }
  if (secret.isNotEmpty && (!_credential(secret) || (cloud && !_credential(access)))) {
    return '每项凭据最多 4096 字节，不能含空白或控制字符。';
  }
  return null;
}

String? passwordError(String old, String next, String repeat) {
  if (old.isEmpty) return '请输入原密码。';
  if (next.trim().runes.length < 12 || utf8.encode(next).length > 512) {
    return '新密码至少 12 个字符，最多 512 字节。';
  }
  if (next != repeat) return '两次输入的新密码不一致。';
  return null;
}
