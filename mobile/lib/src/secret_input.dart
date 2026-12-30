import 'package:flutter/services.dart';
import 'package:flutter/widgets.dart';

/// Keep the platform's password reveal for ordinary edits. When a paste or
/// autofill grows the value by one UTF-16 unit, Flutter can try to reveal
/// just half of a surrogate pair at the *previous* caret position.
class SecretInput extends StatefulWidget {
  const SecretInput(this.builder, {super.key});

  final Widget Function(bool showCursor, List<TextInputFormatter> formatters)
  builder;

  @override
  State<SecretInput> createState() => _SecretInputState();
}

class _SecretInputState extends State<SecretInput> {
  bool _showCursor = true;
  late final _formatters = [TextInputFormatter.withFunction(_guardReveal)];

  static bool _isSurrogate(int unit) => unit >= 0xd800 && unit <= 0xdfff;

  TextEditingValue _guardReveal(TextEditingValue old, TextEditingValue next) {
    final offset = old.selection.baseOffset;
    if (_showCursor &&
        next.text.length == old.text.length + 1 &&
        offset >= 0 &&
        offset < next.text.length &&
        _isSurrogate(next.text.codeUnitAt(offset))) {
      // Pausing the cursor for this frame clears the pending single-unit
      // reveal. Leave the actual text, selection and IME composing range alone.
      setState(() => _showCursor = false);
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (mounted) setState(() => _showCursor = true);
      });
    }
    return next;
  }

  @override
  Widget build(BuildContext context) => widget.builder(_showCursor, _formatters);
}
