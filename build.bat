@echo off
rem Builds MyTranslator.exe next to this script. Requires Python 3.12+.
python -m venv .venv
call .venv\Scripts\activate.bat
pip install -r requirements.txt pyinstaller
pyinstaller --onefile --noconsole --collect-data customtkinter --name MyTranslator --distpath . --workpath build --specpath build app.py
